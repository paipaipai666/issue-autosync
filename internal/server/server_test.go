package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/lock"
)

type fakeRunner struct {
	lockPath   string
	mu         sync.Mutex
	dispatched []IssueTaskKey
	sweeps     int
	notifyCh   chan IssueTaskKey
	dispatchFn func(ctx context.Context, key IssueTaskKey) error
}

func (r *fakeRunner) AcquireHostLock() (*lock.Guard, bool, error) {
	guard, err := lock.Acquire(r.lockPath)
	if errors.Is(err, lock.ErrLocked) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return guard, true, nil
}

func (r *fakeRunner) RunSweepUnlocked(_ context.Context) error {
	r.mu.Lock()
	r.sweeps++
	r.mu.Unlock()
	return nil
}

func (r *fakeRunner) DispatchWebhookIssueUnlocked(ctx context.Context, repoName string, issueNumber int) error {
	return r.recordDispatch(ctx, IssueTaskKey{Kind: TaskKindIssue, Repo: repoName, IssueNumber: issueNumber})
}

func (r *fakeRunner) DispatchWebhookPRUnlocked(ctx context.Context, repoName string, prNumber int) error {
	return r.recordDispatch(ctx, IssueTaskKey{Kind: TaskKindPR, Repo: repoName, IssueNumber: prNumber})
}

func (r *fakeRunner) DispatchWebhookPRMergeUnlocked(ctx context.Context, repoName string, prNumber int) error {
	return r.recordDispatch(ctx, IssueTaskKey{Kind: TaskKindMerge, Repo: repoName, IssueNumber: prNumber})
}

func (r *fakeRunner) recordDispatch(ctx context.Context, key IssueTaskKey) error {
	if r.dispatchFn != nil {
		if err := r.dispatchFn(ctx, key); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.dispatched = append(r.dispatched, key)
	r.mu.Unlock()
	if r.notifyCh != nil {
		r.notifyCh <- key
	}
	return nil
}

func testServerConfig(t *testing.T, secret string) config.Config {
	t.Helper()
	return config.Config{
		LogDir: t.TempDir(),
		Repos: []config.RepoTarget{
			{
				Repo:       "acme/backend",
				RepoOwner:  "acme",
				RepoName:   "backend",
				BaseBranch: "main",
				Labels: config.Labels{
					Pending:    "agent-task",
					Running:    "auto-sync-running",
					Done:       "auto-sync-done",
					Failed:     "auto-sync-failed",
					NeedsHuman: "needs-human",
				},
				Routes: []config.RouteConfig{
					{Label: "agent-task", Profile: "general"},
				},
			},
		},
		Server: config.ServerConfig{
			Listen:        "127.0.0.1:0",
			WebhookPath:   "/webhook/github",
			WebhookSecret: secret,
			PollInterval:  0,
			QueueSize:     8,
		},
	}
}

func signPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestTaskQueueDeduplicationAndBounds(t *testing.T) {
	q := NewTaskQueue(2)
	if ok, full := q.Enqueue(IssueTaskKey{Repo: "Acme/Backend", IssueNumber: 5}); !ok || full {
		t.Fatal("first enqueue failed")
	}
	if ok, full := q.Enqueue(IssueTaskKey{Repo: "acme/backend", IssueNumber: 5}); !ok || full {
		t.Fatal("duplicate enqueue should deduplicate cleanly")
	}
	if q.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", q.Len())
	}
	if ok, full := q.Enqueue(IssueTaskKey{Repo: "acme/backend", IssueNumber: 6}); !ok || full {
		t.Fatal("second enqueue failed")
	}
	if ok, full := q.Enqueue(IssueTaskKey{Repo: "acme/backend", IssueNumber: 7}); ok || !full {
		t.Fatal("expected third enqueue to report full")
	}
	item, ok := q.Pop()
	if !ok || item.IssueNumber != 5 {
		t.Fatalf("Pop() = %+v, %v", item, ok)
	}
}

func TestWebhookSignatureAndEvents(t *testing.T) {
	t.Run("missing secret rejects with 503", func(t *testing.T) {
		srv := New(testServerConfig(t, ""), &fakeRunner{}, nil)
		req := httptest.NewRequest(http.MethodPost, "/webhook/github", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})

	secret := "top-secret-key"
	srv := New(testServerConfig(t, secret), &fakeRunner{}, nil)
	handler := srv.Handler()

	send := func(event string, body string, sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewBufferString(body))
		req.Header.Set("X-GitHub-Event", event)
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Bad signature -> 401
	if rec := send("ping", `{}`, "sha256=deadbeef"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig status = %d, want 401", rec.Code)
	}

	// Valid ping -> 200 pong
	pingBody := `{"zen":"keep it logically awesome"}`
	if rec := send("ping", pingBody, signPayload(secret, []byte(pingBody))); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("ping response = %d %s", rec.Code, rec.Body.String())
	}

	// Valid labeled issue -> 202 queued
	issueBody := `{"action":"labeled","repository":{"full_name":"acme/backend"},"issue":{"number":12,"state":"open","labels":[{"name":"agent-task"}]},"label":{"name":"agent-task"}}`
	if rec := send("issues", issueBody, signPayload(secret, []byte(issueBody))); rec.Code != http.StatusAccepted {
		t.Fatalf("issues labeled status = %d %s, want 202", rec.Code, rec.Body.String())
	}

	// Worker self-comment -> 200 ignored (prevents infinite loop)
	workerComment := `{"action":"created","repository":{"full_name":"acme/backend"},"issue":{"number":12,"state":"open","labels":[{"name":"needs-human"}]},"comment":{"body":"decision\n<!-- dsh-worker -->","author_association":"OWNER"}}`
	if rec := send("issue_comment", workerComment, signPayload(secret, []byte(workerComment))); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("worker comment should be ignored: %d %s", rec.Code, rec.Body.String())
	}

	// Maintainer comment on needs-human issue -> 202 queued
	humanComment := `{"action":"created","repository":{"full_name":"acme/backend"},"issue":{"number":14,"state":"open","labels":[{"name":"needs-human"}]},"comment":{"body":"1A","author_association":"OWNER"}}`
	if rec := send("issue_comment", humanComment, signPayload(secret, []byte(humanComment))); rec.Code != http.StatusAccepted {
		t.Fatalf("human comment status = %d %s, want 202", rec.Code, rec.Body.String())
	}

	// Worker self-comment on PR -> 200 ignored (prevents infinite loop)
	workerPRComment := `{"action":"created","repository":{"full_name":"acme/backend"},"issue":{"number":14,"state":"open","pull_request":{"url":"x"}},"comment":{"body":"updated\n<!-- dsh-pr-handled -->","author_association":"OWNER"}}`
	if rec := send("issue_comment", workerPRComment, signPayload(secret, []byte(workerPRComment))); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("worker PR comment should be ignored: %d %s", rec.Code, rec.Body.String())
	}

	// Maintainer comment on open PR -> 202 queued as PR feedback
	prComment := `{"action":"created","repository":{"full_name":"acme/backend"},"issue":{"number":14,"state":"open","pull_request":{"url":"x"},"labels":[]},"comment":{"body":"Please rename this variable.","author_association":"OWNER"}}`
	if rec := send("issue_comment", prComment, signPayload(secret, []byte(prComment))); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"kind":"pr"`) {
		t.Fatalf("maintainer PR comment should queue pr task: %d %s", rec.Code, rec.Body.String())
	}

	// Cross-repo fork PR review -> 200 ignored
	forkReview := `{"action":"submitted","repository":{"full_name":"acme/backend"},"pull_request":{"number":15,"state":"open","head":{"repo":{"full_name":"someone/backend"}}},"review":{"state":"changes_requested","body":"Fix","author_association":"OWNER"}}`
	if rec := send("pull_request_review", forkReview, signPayload(secret, []byte(forkReview))); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("fork PR review should be ignored: %d %s", rec.Code, rec.Body.String())
	}

	// Same-repo PR changes_requested review -> 202 queued
	prReview := `{"action":"submitted","repository":{"full_name":"acme/backend"},"pull_request":{"number":16,"state":"open","head":{"repo":{"full_name":"acme/backend"}}},"review":{"state":"changes_requested","body":"Add unit tests.","author_association":"MEMBER"}}`
	if rec := send("pull_request_review", prReview, signPayload(secret, []byte(prReview))); rec.Code != http.StatusAccepted {
		t.Fatalf("same-repo PR review status = %d %s, want 202", rec.Code, rec.Body.String())
	}

	// Inline PR review comment -> 202 queued
	inlineComment := `{"action":"created","repository":{"full_name":"acme/backend"},"pull_request":{"number":17,"state":"open","head":{"repo":{"full_name":"acme/backend"}}},"comment":{"body":"Handle nil pointer","author_association":"COLLABORATOR"}}`
	if rec := send("pull_request_review_comment", inlineComment, signPayload(secret, []byte(inlineComment))); rec.Code != http.StatusAccepted {
		t.Fatalf("inline PR review comment status = %d %s, want 202", rec.Code, rec.Body.String())
	}

	// Health endpoint check
	hReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	hRec := httptest.NewRecorder()
	handler.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", hRec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(hRec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health["status"] != "ok" || health["queue_depth"] != float64(5) || health["max_concurrency"] != float64(1) {
		t.Fatalf("unexpected healthz payload: %+v", health)
	}
}

func TestServerRunStartupSweepAndShutdown(t *testing.T) {
	cfg := testServerConfig(t, "sec")
	cfg.Server.PollInterval = 20 * time.Millisecond
	runner := &fakeRunner{
		lockPath: filepath.Join(t.TempDir(), "serve.lock"),
		notifyCh: make(chan IssueTaskKey, 2),
	}
	srv := New(cfg, runner, nil)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()

	// Enqueue an item directly to verify consumer loop processes both sweep and queue.
	srv.queue.Enqueue(IssueTaskKey{Repo: "acme/backend", IssueNumber: 88})

	select {
	case got := <-runner.notifyCh:
		if got.IssueNumber != 88 {
			t.Fatalf("dispatched = %+v, want #88", got)
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("timed out waiting for queued task dispatch")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Server.Run() returned error on graceful shutdown: %v", err)
	}
	runner.mu.Lock()
	sweeps := runner.sweeps
	runner.mu.Unlock()
	if sweeps == 0 {
		t.Fatal(fmt.Sprintf("expected at least 1 startup/periodic sweep, got %d", sweeps))
	}
}

func TestTaskQueueInFlightAndRequeue(t *testing.T) {
	q := NewTaskQueue(4)
	item := IssueTaskKey{Kind: TaskKindPR, Repo: "acme/backend", IssueNumber: 42}

	if ok, full := q.Enqueue(item); !ok || full {
		t.Fatal("initial enqueue failed")
	}
	popped, ok := q.Pop()
	if !ok || popped.Kind != TaskKindPR || popped.IssueNumber != 42 {
		t.Fatalf("Pop() = %+v, %v", popped, ok)
	}
	// Enqueue while in flight should schedule exactly one trailing requeue, not push to items yet.
	if ok, full := q.Enqueue(item); !ok || full {
		t.Fatal("requeue while inFlight failed")
	}
	if q.Len() != 0 {
		t.Fatalf("expected Len() = 0 while in flight, got %d", q.Len())
	}
	q.Complete(popped)
	if q.Len() != 1 {
		t.Fatalf("expected trailing item re-enqueued on Complete, Len() = %d", q.Len())
	}
}

func TestServerConcurrentWebhookWorkers(t *testing.T) {
	cfg := testServerConfig(t, "sec")
	cfg.MaxConcurrency = 2
	cfg.Server.PollInterval = 0

	var active atomic.Int32
	var maxSeen atomic.Int32
	bothEntered := make(chan struct{})
	var closeOnce sync.Once

	runner := &fakeRunner{
		lockPath: filepath.Join(t.TempDir(), "serve-concurrent.lock"),
		notifyCh: make(chan IssueTaskKey, 4),
		dispatchFn: func(_ context.Context, _ IssueTaskKey) error {
			cur := active.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				closeOnce.Do(func() { close(bothEntered) })
			}
			select {
			case <-bothEntered:
			case <-time.After(2 * time.Second):
				active.Add(-1)
				return errors.New("timed out waiting for concurrent webhook workers")
			}
			active.Add(-1)
			return nil
		},
	}

	srv := New(cfg, runner, nil)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()

	srv.queue.Enqueue(IssueTaskKey{Kind: TaskKindIssue, Repo: "acme/backend", IssueNumber: 1})
	srv.queue.Enqueue(IssueTaskKey{Kind: TaskKindPR, Repo: "acme/backend", IssueNumber: 2})

	for i := 0; i < 2; i++ {
		select {
		case <-runner.notifyCh:
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatal("timed out waiting for concurrent dispatches")
		}
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Server.Run() error = %v", err)
	}
	if maxSeen.Load() < 2 {
		t.Fatalf("expected maxSeen concurrent workers >= 2, got %d", maxSeen.Load())
	}
}

func TestParsePullRequestMergeEvents(t *testing.T) {
	cfg := testServerConfig(t, "")
	target := cfg.Repos[0]
	target.Automerge = config.AutomergeConfig{Mode: "enforce", RequireLabel: "automerge", MaxRisk: "patch"}
	cfg.Repos = []config.RepoTarget{target}

	base := `{"action":"synchronize","repository":{"full_name":"acme/backend"},"pull_request":{"number":21,"state":"open","labels":[{"name":"automerge"}],"base":{"ref":"main"},"head":{"sha":"abc","repo":{"full_name":"acme/backend"}}}}`
	key, queued, ignored, err := ParseWebhookEvent(cfg, "pull_request", []byte(base))
	if err != nil || ignored || !queued || key.Kind != TaskKindMerge || key.IssueNumber != 21 {
		t.Fatalf("pull_request merge event = %+v queued=%v ignored=%v err=%v", key, queued, ignored, err)
	}

	withoutLabel := `{"action":"synchronize","repository":{"full_name":"acme/backend"},"pull_request":{"number":22,"state":"open","labels":[],"base":{"ref":"main"},"head":{"sha":"abc","repo":{"full_name":"acme/backend"}}}}`
	if _, queued, _, _ := ParseWebhookEvent(cfg, "pull_request", []byte(withoutLabel)); queued {
		t.Fatal("pull request without the opt-in label was queued")
	}

	otherLabel := `{"action":"labeled","repository":{"full_name":"acme/backend"},"pull_request":{"number":23,"state":"open","labels":[{"name":"automerge"}],"base":{"ref":"main"},"head":{"sha":"abc","repo":{"full_name":"acme/backend"}}},"label":{"name":"documentation"}}`
	if _, queued, _, _ := ParseWebhookEvent(cfg, "pull_request", []byte(otherLabel)); queued {
		t.Fatal("an unrelated label event was queued")
	}

	fork := `{"action":"synchronize","repository":{"full_name":"acme/backend"},"pull_request":{"number":24,"state":"open","labels":[{"name":"automerge"}],"base":{"ref":"main"},"head":{"sha":"abc","repo":{"full_name":"someone/backend"}}}}`
	if _, queued, _, _ := ParseWebhookEvent(cfg, "pull_request", []byte(fork)); queued {
		t.Fatal("fork pull request was queued")
	}

	suite := `{"action":"completed","repository":{"full_name":"acme/backend"},"check_suite":{"head_sha":"abc","conclusion":"success","pull_requests":[{"number":25,"state":"open","base":{"ref":"main"},"head":{"sha":"abc","repo":{"full_name":"acme/backend"}}}]}}`
	key, queued, ignored, err = ParseWebhookEvent(cfg, "check_suite", []byte(suite))
	if err != nil || ignored || !queued || key.Kind != TaskKindMerge || key.IssueNumber != 25 {
		t.Fatalf("check_suite merge event = %+v queued=%v ignored=%v err=%v", key, queued, ignored, err)
	}

	disabled := cfg.Repos[0]
	disabled.Automerge.Mode = "off"
	cfg.Repos = []config.RepoTarget{disabled}
	if _, queued, _, _ := ParseWebhookEvent(cfg, "pull_request", []byte(base)); queued {
		t.Fatal("merge event queued while the pipeline is off")
	}
}
