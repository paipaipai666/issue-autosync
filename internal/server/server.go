package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/lock"
	"github.com/paipaipai666/issue-autosync/internal/panel"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

// liveSource is implemented by a runner that publishes its in-process runs.
type liveSource interface {
	LiveRuns() *runlog.Live
}

const maxWebhookBodyBytes int64 = 2 * 1024 * 1024

// Runner defines the worker operations orchestrated by the serve daemon.
type Runner interface {
	AcquireHostLock() (*lock.Guard, bool, error)
	RunSweepUnlocked(ctx context.Context) error
	DispatchWebhookIssueUnlocked(ctx context.Context, repoName string, issueNumber int) error
	DispatchWebhookPRUnlocked(ctx context.Context, repoName string, prNumber int) error
}

// Server runs the HTTP webhook listener alongside periodic reconciliation sweeps.
type Server struct {
	cfg           config.Config
	runner        Runner
	queue         *TaskQueue
	logger        *log.Logger
	started       time.Time
	activeWorkers atomic.Int32
	sweepRunning  atomic.Bool
	panel         http.Handler
}

// New creates a Server configured from cfg.
func New(cfg config.Config, runner Runner, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	if strings.TrimSpace(cfg.Server.Listen) == "" {
		cfg.Server.Listen = "127.0.0.1:8080"
	}
	if strings.TrimSpace(cfg.Server.WebhookPath) == "" {
		cfg.Server.WebhookPath = "/webhook/github"
	}
	if cfg.Server.QueueSize <= 0 {
		cfg.Server.QueueSize = 128
	}
	srv := &Server{
		cfg:     cfg,
		runner:  runner,
		queue:   NewTaskQueue(cfg.Server.QueueSize),
		logger:  logger,
		started: time.Now(),
	}
	srv.panel = srv.newPanel(runner)
	return srv
}

func (s *Server) newPanel(runner Runner) http.Handler {
	if !s.cfg.Panel.Enabled {
		return nil
	}
	auth, err := panel.NewAuth(panel.AuthOptions{
		User: s.cfg.Panel.User, PasswordHash: s.cfg.Panel.PasswordHash, Secret: s.cfg.Panel.Secret,
		TTL: s.cfg.Panel.SessionTTL, LoginLimit: 5, LoginWindow: 5 * time.Minute,
	})
	if err != nil {
		s.logger.Printf("panel disabled: %v", err)
		return nil
	}
	var live *runlog.Live
	if source, ok := runner.(liveSource); ok {
		live = source.LiveRuns()
	}
	return panel.New(panel.Options{
		Auth: auth, LogDir: s.cfg.LogDir, Repos: s.cfg.EffectiveRepos(), Profiles: s.cfg.Profiles,
		Live: live, RunRetentionDays: s.cfg.Panel.RunRetentionDays,
		Stats: func() panel.Stats {
			return panel.Stats{
				QueueDepth:     s.queue.Len(),
				ActiveWorkers:  int(s.activeWorkers.Load()),
				MaxConcurrency: s.cfg.EffectiveMaxConcurrency(),
				Uptime:         time.Since(s.started),
			}
		},
	})
}

// Handler returns the HTTP router exposing /healthz, the webhook endpoint, and the panel.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc(s.cfg.Server.WebhookPath, s.handleWebhook)
	if s.panel != nil {
		mux.Handle("/panel/", s.panel)
	}
	return mux
}

// Run acquires the host lock, starts the HTTP webhook server and worker loop, and blocks until ctx cancels.
func (s *Server) Run(ctx context.Context) error {
	if s.runner == nil {
		return errors.New("server runner is nil")
	}

	guard, acquired, err := s.runner.AcquireHostLock()
	if err != nil {
		return err
	}
	if !acquired {
		return errors.New("another issue-autosync instance is already holding the host lock")
	}
	defer func() { _ = guard.Release() }()

	ln, err := net.Listen("tcp", s.cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.Server.Listen, err)
	}
	s.logger.Printf("issue-autosync serve listening on http://%s (webhook=%s, secret_configured=%v, poll_interval=%s, max_concurrency=%d)",
		ln.Addr().String(), s.cfg.Server.WebhookPath, s.cfg.Server.WebhookSecret != "", s.cfg.Server.PollInterval, s.cfg.EffectiveMaxConcurrency())

	httpSrv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	httpErrCh := make(chan error, 1)
	go func() {
		if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			httpErrCh <- serveErr
			return
		}
		httpErrCh <- nil
	}()

	var workerWg sync.WaitGroup
	concurrency := s.cfg.EffectiveMaxConcurrency()
	for i := 0; i < concurrency; i++ {
		workerWg.Add(1)
		go func() {
			defer workerWg.Done()
			s.workerLoop(ctx)
		}()
	}
	if s.cfg.Server.PollInterval > 0 {
		workerWg.Add(1)
		go func() {
			defer workerWg.Done()
			s.sweepLoop(ctx)
		}()
	}

	var retErr error
	select {
	case <-ctx.Done():
	case serveErr := <-httpErrCh:
		if serveErr != nil {
			retErr = serveErr
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	workerWg.Wait()
	return retErr
}

func (s *Server) workerLoop(ctx context.Context) {
	for {
		for ctx.Err() == nil {
			item, ok := s.queue.Pop()
			if !ok {
				break
			}
			s.dispatchQueueItem(ctx, item)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.queue.Wake():
		}
	}
}

func (s *Server) dispatchQueueItem(ctx context.Context, item IssueTaskKey) {
	s.activeWorkers.Add(1)
	defer s.activeWorkers.Add(-1)
	defer s.queue.Complete(item)

	var err error
	if normalizeKind(item.Kind) == TaskKindPR {
		err = s.runner.DispatchWebhookPRUnlocked(ctx, item.Repo, item.IssueNumber)
	} else {
		err = s.runner.DispatchWebhookIssueUnlocked(ctx, item.Repo, item.IssueNumber)
	}
	if err != nil && ctx.Err() == nil {
		s.logger.Printf("webhook dispatch %s %s#%d failed: %v", normalizeKind(item.Kind), item.Repo, item.IssueNumber, err)
	}
}

func (s *Server) sweepLoop(ctx context.Context) {
	runSweep := func() {
		if ctx.Err() != nil {
			return
		}
		s.sweepRunning.Store(true)
		err := s.runner.RunSweepUnlocked(ctx)
		s.sweepRunning.Store(false)
		if err != nil && ctx.Err() == nil {
			s.logger.Printf("periodic sweep failed: %v", err)
		}
	}

	runSweep()
	ticker := time.NewTicker(s.cfg.Server.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runSweep()
		}
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	active := s.activeWorkers.Load()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"mode":            "serve",
		"queue_depth":     s.queue.Len(),
		"running":         active > 0 || s.sweepRunning.Load(),
		"active_workers":  active,
		"max_concurrency": s.cfg.EffectiveMaxConcurrency(),
		"webhook_enabled": s.cfg.Server.WebhookSecret != "",
		"uptime_seconds":  int64(time.Since(s.started).Seconds()),
	})
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.cfg.Server.WebhookSecret == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "webhook secret is not configured"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload too large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
		return
	}

	if !VerifySignature(s.cfg.Server.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid webhook signature"})
		return
	}

	eventType := r.Header.Get("X-GitHub-Event")
	task, enqueue, isPing, err := ParseWebhookEvent(s.cfg, eventType, body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if isPing {
		writeJSON(w, http.StatusOK, map[string]string{"status": "pong"})
		return
	}
	if !enqueue {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
		return
	}
	queued, full := s.queue.Enqueue(task)
	if full || !queued {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task queue is full"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "queued",
		"kind":   normalizeKind(task.Kind),
		"repo":   task.Repo,
		"issue":  task.IssueNumber,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
