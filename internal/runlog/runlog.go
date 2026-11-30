// Package runlog records run and step history as append-only JSONL and folds it back into runs.
package runlog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Event types written to and read from the day files.
const (
	EventRunStarted   = "run_started"
	EventStepStarted  = "step_started"
	EventStepFinished = "step_finished"
	EventUsage        = "usage"
	EventRunFinished  = "run_finished"
)

// Run statuses. Running is what a started run folds to before its finish event.
const (
	StatusRunning     = "running"
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusNeedsHuman  = "needs-human"
	StatusInterrupted = "interrupted"
)

const dayLayout = "2006-01-02"

// Usage is the token and cost accounting an agent reported for one step.
type Usage struct {
	Input      int     `json:"input"`
	Output     int     `json:"output"`
	CacheRead  int     `json:"cache_read,omitempty"`
	CacheWrite int     `json:"cache_write,omitempty"`
	Total      int     `json:"total"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
}

// Event is one line in a day file.
type Event struct {
	Type string    `json:"type"`
	ID   string    `json:"id"`
	Time time.Time `json:"time"`

	Repo     string    `json:"repo,omitempty"`
	Issue    int       `json:"issue,omitempty"`
	Profile  string    `json:"profile,omitempty"`
	Risk     string    `json:"risk,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Worker   string    `json:"worker,omitempty"`
	LogFile  string    `json:"log_file,omitempty"`
	Pending  string    `json:"pending,omitempty"`
	Status   string    `json:"status,omitempty"`
	Finished time.Time `json:"finished,omitempty"`

	Path     string `json:"path,omitempty"`
	Node     string `json:"node,omitempty"`
	NodeType string `json:"node_type,omitempty"`
	Attempt  int    `json:"attempt,omitempty"`

	Exit     *int          `json:"exit,omitempty"`
	Duration time.Duration `json:"duration_ns,omitempty"`
	Output   string        `json:"output,omitempty"`
	Usage    *Usage        `json:"usage,omitempty"`
}

// Step is one execution of a node inside a run.
type Step struct {
	Path     string
	Node     string
	Type     string
	Attempt  int
	Started  time.Time
	Finished time.Time
	Duration time.Duration
	Exit     *int
	Output   string
	Usage    Usage
	HasUsage bool
}

// Run is one execution attempt of a task, folded from its events.
type Run struct {
	ID       string
	Repo     string
	Issue    int
	Profile  string
	Risk     string
	Branch   string
	Worker   string
	LogFile  string
	Status   string
	Pending  string
	Started  time.Time
	Finished time.Time
	Steps    []Step
	Usage    Usage
	HasUsage bool
}

// NewID builds a URL-safe run identifier that stays unique per start time.
func NewID(repo string, issue int, started time.Time) string {
	slug := strings.ReplaceAll(strings.TrimSpace(repo), "/", "-")
	if slug == "" {
		slug = "unknown"
	}
	return fmt.Sprintf("%s-%d-%d", slug, issue, started.UTC().Unix())
}

// Writer appends events to one day file per event date.
type Writer struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

// NewWriter opens (creating if needed) the run record directory.
func NewWriter(dir string, now func() time.Time) (*Writer, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("run log directory is empty")
	}
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create run log directory: %w", err)
	}
	return &Writer{dir: dir, now: now}, nil
}

// Write appends one event. A zero event time is stamped with the writer clock.
func (w *Writer) Write(event Event) error {
	if event.Time.IsZero() {
		event.Time = w.now().UTC()
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()
	path := filepath.Join(w.dir, event.Time.UTC().Format(dayLayout)+".jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open run log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("append run log: %w", err)
	}
	return nil
}

// Cleanup removes day files older than retentionDays. Files it does not
// recognize as day files are left alone.
func Cleanup(dir string, retentionDays int, now time.Time) (int, error) {
	if retentionDays <= 0 || strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := now.UTC().AddDate(0, 0, -retentionDays)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		day, ok := parseDayFile(entry.Name())
		if !ok || !day.Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func parseDayFile(name string) (time.Time, bool) {
	if !strings.HasSuffix(name, ".jsonl") {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation(dayLayout, strings.TrimSuffix(name, ".jsonl"), time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}

// Load folds every day file at or after since into runs, newest first. A run
// whose finish event is missing is marked interrupted. Unreadable lines are
// skipped so one torn write cannot hide the rest of the history.
func Load(dir string, since time.Time) ([]*Run, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sinceDay := time.Time{}
	if !since.IsZero() {
		sinceDay = since.UTC().Truncate(24 * time.Hour)
	}

	runs := map[string]*Run{}
	var order []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		day, ok := parseDayFile(entry.Name())
		if !ok {
			continue
		}
		if !sinceDay.IsZero() && day.Before(sinceDay) {
			continue
		}
		if err := readDay(filepath.Join(dir, entry.Name()), runs, &order); err != nil {
			return nil, err
		}
	}

	result := make([]*Run, 0, len(order))
	for _, id := range order {
		run := runs[id]
		if run.Status == "" || run.Status == StatusRunning {
			run.Status = StatusInterrupted
		}
		result = append(result, run)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Started.Equal(result[j].Started) {
			return result[i].ID > result[j].ID
		}
		return result[i].Started.After(result[j].Started)
	})
	return result, nil
}

func readDay(path string, runs map[string]*Run, order *[]string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var event Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.Type == "" || event.ID == "" {
			continue
		}
		run, ok := runs[event.ID]
		if !ok {
			run = &Run{ID: event.ID}
			runs[event.ID] = run
			*order = append(*order, event.ID)
		}
		applyEvent(run, event)
	}
	return scanner.Err()
}

func applyEvent(run *Run, event Event) {
	switch event.Type {
	case EventRunStarted:
		run.Repo = event.Repo
		run.Issue = event.Issue
		run.Profile = event.Profile
		run.Risk = event.Risk
		run.Branch = event.Branch
		run.Worker = event.Worker
		run.LogFile = event.LogFile
		run.Started = event.Time
		run.Status = StatusRunning
	case EventStepStarted:
		run.Steps = append(run.Steps, Step{
			Path: event.Path, Node: event.Node, Type: event.NodeType,
			Attempt: event.Attempt, Started: event.Time,
		})
	case EventStepFinished:
		step := findStep(run, event.Path)
		if step == nil {
			return
		}
		step.Finished = event.Time
		step.Duration = event.Duration
		step.Exit = event.Exit
		step.Output = event.Output
	case EventUsage:
		if event.Usage == nil {
			return
		}
		addUsage(&run.Usage, *event.Usage)
		run.HasUsage = true
		if step := findStep(run, event.Path); step != nil {
			addUsage(&step.Usage, *event.Usage)
			step.HasUsage = true
		}
	case EventRunFinished:
		run.Status = event.Status
		if run.Status == "" {
			run.Status = StatusDone
		}
		run.Pending = event.Pending
		run.Finished = event.Finished
		if run.Finished.IsZero() {
			run.Finished = event.Time
		}
		if run.Started.IsZero() {
			run.Started = event.Time
		}
	}
}

func findStep(run *Run, path string) *Step {
	for i := len(run.Steps) - 1; i >= 0; i-- {
		if run.Steps[i].Path == path {
			return &run.Steps[i]
		}
	}
	return nil
}

func addUsage(total *Usage, usage Usage) {
	total.Input += usage.Input
	total.Output += usage.Output
	total.CacheRead += usage.CacheRead
	total.CacheWrite += usage.CacheWrite
	total.Total += usage.Total
	total.CostUSD += usage.CostUSD
}

// Add folds another usage into u.
func (u *Usage) Add(other Usage) {
	addUsage(u, other)
}

// LiveRun is the in-process state of a run that has not finished yet.
type LiveRun struct {
	ID          string    `json:"id"`
	Repo        string    `json:"repo"`
	Issue       int       `json:"issue"`
	Profile     string    `json:"profile"`
	Started     time.Time `json:"started"`
	CurrentPath string    `json:"current_path"`
	CurrentNode string    `json:"current_node"`
	StepStarted time.Time `json:"step_started"`
	Steps       int       `json:"steps"`
}

// Live is the registry of runs this process is executing right now.
type Live struct {
	mu   sync.RWMutex
	runs map[string]LiveRun
}

// NewLive returns an empty live registry.
func NewLive() *Live {
	return &Live{runs: map[string]LiveRun{}}
}

// Start registers a run as in progress.
func (l *Live) Start(run LiveRun) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runs[run.ID] = run
}

// Step records that the run entered a step.
func (l *Live) Step(id, path, nodeType string, at time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	run, ok := l.runs[id]
	if !ok {
		return
	}
	run.CurrentPath = path
	run.StepStarted = at
	run.Steps++
	l.runs[id] = run
}

// Done removes a finished run.
func (l *Live) Done(id string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.runs, id)
}

// Snapshot returns the in-progress runs, oldest start first.
func (l *Live) Snapshot() []LiveRun {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	result := make([]LiveRun, 0, len(l.runs))
	for _, run := range l.runs {
		result = append(result, run)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Started.Before(result[j].Started) })
	return result
}
