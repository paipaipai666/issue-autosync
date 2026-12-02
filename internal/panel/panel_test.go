package panel_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/panel"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

type fixture struct {
	handler http.Handler
	auth    *panel.Auth
	logDir  string
	runID   string
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	logDir := t.TempDir()
	auth, err := panel.NewAuth(panel.AuthOptions{
		User: "ops", PasswordHash: panel.HashPassword("pw", 4096), Secret: "secret",
		TTL: time.Hour, LoginLimit: 3, LoginWindow: 5 * time.Minute,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}

	runID := runlog.NewID("acme/widget", 42, now)
	logPath := filepath.Join(logDir, "issue-acme-widget-42-2026-11-30T09-00-00.log")
	if err := os.WriteFile(logPath, []byte("line one\nline two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := runlog.NewWriter(filepath.Join(logDir, "runs"), func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	exit := 0
	events := []runlog.Event{
		{Type: runlog.EventRunStarted, ID: runID, Time: now, Repo: "acme/widget", Issue: 42, Profile: "general", Risk: "patch", Branch: "auto/fix-42", LogFile: logPath},
		{Type: runlog.EventStepStarted, ID: runID, Time: now.Add(time.Second), Path: "implement", Node: "implement", NodeType: "agent"},
		{Type: runlog.EventUsage, ID: runID, Time: now.Add(10 * time.Second), Path: "implement", Usage: &runlog.Usage{Input: 100, Output: 20, Total: 120}},
		{Type: runlog.EventStepFinished, ID: runID, Time: now.Add(30 * time.Second), Path: "implement", Node: "implement", NodeType: "agent", Exit: &exit, Duration: 29 * time.Second, Output: "ok"},
		{Type: runlog.EventRunFinished, ID: runID, Time: now.Add(time.Minute), Finished: now.Add(time.Minute), Status: runlog.StatusDone},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}

	handler := panel.New(panel.Options{
		Auth:   auth,
		LogDir: logDir,
		Repos: []config.RepoTarget{{
			Repo: "acme/widget",
			Routes: []config.RouteConfig{
				{Label: "agent-task", Profile: "general"},
				{Label: "investigate", Profile: "investigate"},
			},
		}},
		Profiles: map[string]config.ProfileConfig{
			"general":     {Mode: config.ProfileModeGeneral, VerifyCommands: []string{"go test ./..."}},
			"investigate": {Mode: config.ProfileModeInvestigate},
		},
		Live: runlog.NewLive(),
		Stats: func() panel.Stats {
			return panel.Stats{QueueDepth: 2, ActiveWorkers: 1, MaxConcurrency: 4, Uptime: 90 * time.Second}
		},
		Now: func() time.Time { return now },
	})
	return &fixture{handler: handler, auth: auth, logDir: logDir, runID: runID, now: now}
}

func (f *fixture) do(t *testing.T, method, target string, body url.Values, authed bool) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		reader = strings.NewReader(body.Encode())
	} else {
		reader = strings.NewReader("")
	}
	request := httptest.NewRequest(method, target, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if authed {
		request.AddCookie(&http.Cookie{Name: "issue_autosync_panel", Value: f.auth.Sign("ops")})
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func TestPanelRedirectsToLogin(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodGet, "/panel/", nil, false)
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", recorder.Code)
	}
	if location := recorder.Header().Get("Location"); location != "/panel/login" {
		t.Fatalf("Location = %q", location)
	}
}

func TestPanelLoginSetsSessionAndLimitsAttempts(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodPost, "/panel/login", url.Values{"user": {"ops"}, "password": {"pw"}}, false)
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", recorder.Code)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "issue_autosync_panel" || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %#v", cookies)
	}

	page := f.do(t, http.MethodGet, "/panel/", nil, true)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "队列") {
		t.Fatalf("overview status = %d, body = %s", page.Code, page.Body.String())
	}
	for _, want := range []string{"每日 token", "状态分布", `class="chart"`, `class="bar today"`} {
		if !strings.Contains(page.Body.String(), want) {
			t.Fatalf("overview missing %q", want)
		}
	}

	for range 3 {
		f.do(t, http.MethodPost, "/panel/login", url.Values{"user": {"ops"}, "password": {"wrong"}}, false)
	}
	blocked := f.do(t, http.MethodPost, "/panel/login", url.Values{"user": {"ops"}, "password": {"pw"}}, false)
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("status after the limit = %d, want 429", blocked.Code)
	}
}

func TestPanelAPIRequiresSession(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodGet, "/panel/api/runs", nil, false)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
}

func TestPanelRunsAPIAndDetail(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodGet, "/panel/api/runs", nil, true)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	var runs struct {
		Runs []struct {
			ID     string `json:"id"`
			Repo   string `json:"repo"`
			Issue  int    `json:"issue"`
			Status string `json:"status"`
			Tokens struct {
				Total int `json:"total"`
			} `json:"tokens"`
			StepCount int `json:"step_count"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode: %v (%s)", err, recorder.Body.String())
	}
	if len(runs.Runs) != 1 || runs.Runs[0].ID != f.runID {
		t.Fatalf("runs = %+v", runs.Runs)
	}
	if runs.Runs[0].Status != "done" || runs.Runs[0].StepCount != 1 || runs.Runs[0].Tokens.Total != 120 {
		t.Fatalf("run = %+v", runs.Runs[0])
	}

	detail := f.do(t, http.MethodGet, "/panel/api/runs/"+f.runID, nil, true)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	if !strings.Contains(detail.Body.String(), `"path":"implement"`) {
		t.Fatalf("detail body = %s", detail.Body.String())
	}
}

func TestPanelLogEndpointRefusesTraversal(t *testing.T) {
	f := newFixture(t)
	traversal := f.do(t, http.MethodGet, "/panel/api/log?run="+f.runID+"&file="+url.QueryEscape("../../etc/passwd"), nil, true)
	if traversal.Code != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, want 400", traversal.Code)
	}
	log := f.do(t, http.MethodGet, "/panel/api/log?run="+f.runID, nil, true)
	if log.Code != http.StatusOK || !strings.Contains(log.Body.String(), "line two") {
		t.Fatalf("log status = %d, body = %s", log.Code, log.Body.String())
	}
}

func TestPanelWorkflowGraphShowsNodesAndGuards(t *testing.T) {
	f := newFixture(t)
	page := f.do(t, http.MethodGet, "/panel/workflows/acme/widget/general", nil, true)
	if page.Code != http.StatusOK {
		t.Fatalf("status = %d", page.Code)
	}
	body := page.Body.String()
	for _, want := range []string{"<svg", "implement", "regate", "tree_changed", "最多 2 次", "节点耗时"} {
		if !strings.Contains(body, want) {
			t.Fatalf("workflow page missing %q", want)
		}
	}
	general := f.do(t, http.MethodGet, "/panel/workflows/acme/widget/general", nil, true)
	if !strings.Contains(general.Body.String(), "bar-row") {
		t.Fatal("workflow page has no node duration bars for a profile with runs")
	}
	investigate := f.do(t, http.MethodGet, "/panel/workflows/acme/widget/investigate", nil, true)
	if !strings.Contains(investigate.Body.String(), "investigate") {
		t.Fatal("investigate workflow page missing its node")
	}
}

func TestPanelWorkflowsAPIExpandsBuiltins(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodGet, "/panel/api/workflows", nil, true)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	var payload struct {
		Workflows []struct {
			Repo    string          `json:"repo"`
			Profile string          `json:"profile"`
			Outcome string          `json:"outcome"`
			Nodes   []workflow.Node `json:"nodes"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Workflows) != 2 {
		t.Fatalf("workflows = %+v", payload.Workflows)
	}
	if payload.Workflows[0].Profile != "general" || len(payload.Workflows[0].Nodes) < 4 {
		t.Fatalf("general workflow = %+v", payload.Workflows[0])
	}
}

func TestPanelRunPageShowsStepDurations(t *testing.T) {
	f := newFixture(t)
	recorder := f.do(t, http.MethodGet, "/panel/runs/"+f.runID, nil, true)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := recorder.Body.String()
	for _, want := range []string{"step-bar", "运行日志", "issue-acme-widget-42-2026-11-30T09-00-00.log"} {
		if !strings.Contains(body, want) {
			t.Fatalf("run page missing %q", want)
		}
	}
}
