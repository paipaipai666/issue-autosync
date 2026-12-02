package server

import (
	"strconv"
	"strings"
	"sync"
)

const (
	// TaskKindIssue dispatches webhook-triggered issue runs or resumes.
	TaskKindIssue = "issue"
	// TaskKindPR dispatches webhook-triggered PR review feedback runs.
	TaskKindPR = "pr"
	// TaskKindMerge dispatches the pull-request review and merge pipeline.
	TaskKindMerge = "merge"
)

// IssueTaskKey uniquely identifies a queued repository issue or PR feedback task.
type IssueTaskKey struct {
	Kind        string
	Repo        string
	IssueNumber int
}

// TaskQueue is a thread-safe deduplicated FIFO queue for webhook-triggered tasks.
type TaskQueue struct {
	mu       sync.Mutex
	capacity int
	items    []IssueTaskKey
	pending  map[string]bool
	inFlight map[string]bool
	requeue  map[string]IssueTaskKey
	wakeCh   chan struct{}
}

// NewTaskQueue creates a bounded deduplicated TaskQueue.
func NewTaskQueue(capacity int) *TaskQueue {
	if capacity <= 0 {
		capacity = 128
	}
	return &TaskQueue{
		capacity: capacity,
		pending:  make(map[string]bool),
		inFlight: make(map[string]bool),
		requeue:  make(map[string]IssueTaskKey),
		wakeCh:   make(chan struct{}, 1),
	}
}

// Enqueue adds item unless an identical repo/kind/number is already queued.
// If an identical key is currently in flight, it is marked for a single trailing requeue on Complete.
// Returns (queued, full). Deduplicated items return (true, false).
func (q *TaskQueue) Enqueue(item IssueTaskKey) (bool, bool) {
	item.Kind = normalizeKind(item.Kind)

	q.mu.Lock()
	defer q.mu.Unlock()

	key := dedupKey(item)
	if q.pending[key] {
		return true, false
	}
	if q.inFlight[key] {
		q.requeue[key] = item
		return true, false
	}
	if len(q.items) >= q.capacity {
		return false, true
	}
	q.items = append(q.items, item)
	q.pending[key] = true
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	return true, false
}

// Pop removes and returns the oldest queued task and marks it in-flight, or false if empty.
func (q *TaskQueue) Pop() (IssueTaskKey, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.items) == 0 {
		return IssueTaskKey{}, false
	}
	item := q.items[0]
	item.Kind = normalizeKind(item.Kind)
	if len(q.items) == 1 {
		q.items = nil
	} else {
		q.items = q.items[1:]
	}
	key := dedupKey(item)
	delete(q.pending, key)
	q.inFlight[key] = true
	if len(q.items) > 0 {
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}
	return item, true
}

// Complete marks an in-flight task finished and re-enqueues a trailing webhook event if one arrived.
func (q *TaskQueue) Complete(item IssueTaskKey) {
	item.Kind = normalizeKind(item.Kind)

	q.mu.Lock()
	defer q.mu.Unlock()

	key := dedupKey(item)
	delete(q.inFlight, key)
	if next, ok := q.requeue[key]; ok {
		delete(q.requeue, key)
		if !q.pending[key] {
			q.items = append(q.items, next)
			q.pending[key] = true
			select {
			case q.wakeCh <- struct{}{}:
			default:
			}
		}
	}
}

// Len returns the number of queued items waiting for execution.
func (q *TaskQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// Wake returns a channel signaled whenever new items are available.
func (q *TaskQueue) Wake() <-chan struct{} {
	return q.wakeCh
}

func normalizeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case TaskKindPR:
		return TaskKindPR
	case TaskKindMerge:
		return TaskKindMerge
	default:
		return TaskKindIssue
	}
}

func dedupKey(item IssueTaskKey) string {
	return normalizeKind(item.Kind) + ":" + strings.ToLower(strings.TrimSpace(item.Repo)) + "#" + strconv.Itoa(item.IssueNumber)
}
