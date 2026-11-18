package doctor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestDoctorRunChecksAndFormatting(t *testing.T) {
	var notifyHits atomic.Int32
	notifySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notifyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer notifySrv.Close()

	cfg := config.Config{
		LogDir:         t.TempDir(),
		WorkspaceRoot:  t.TempDir(),
		MaxConcurrency: 2,
		GitCommand:     "git",
		GHCommand:      "nonexistent-gh-cli-for-doctor-test",
		Agent:          "dsh",
		DSHCommand:     "nonexistent-dsh-cli-for-doctor-test",
		Profiles:       config.BuiltinProfiles(),
		Sandbox: config.SandboxConfig{
			Mode: "off",
		},
		Notify: config.NotifyConfig{
			Targets: []config.NotifyTarget{
				{Type: "generic", URL: notifySrv.URL},
			},
		},
		Repos: []config.RepoTarget{
			{
				Repo:       "acme/backend",
				BaseBranch: "main",
				Routes:     []config.RouteConfig{{Label: "agent-task", Profile: "general"}},
			},
		},
	}

	report := Run(context.Background(), cfg, Options{
		SkipRemote: true,
		TestNotify: true,
	})
	if !report.HasFailures() {
		t.Fatalf("expected failures due to missing gh/dsh binaries, got:\n%s", FormatReport(report))
	}
	if notifyHits.Load() != 1 {
		t.Fatalf("expected 1 test notification request, got %d", notifyHits.Load())
	}

	byName := make(map[string]CheckResult, len(report.Checks))
	for _, c := range report.Checks {
		byName[c.Name] = c
	}
	if byName["config"].Status != StatusOK {
		t.Fatalf("config check = %+v, want ok", byName["config"])
	}
	if byName["directories"].Status != StatusOK {
		t.Fatalf("directories check = %+v, want ok", byName["directories"])
	}
	if byName["git"].Status != StatusOK {
		t.Fatalf("git check = %+v, want ok", byName["git"])
	}
	if byName["sandbox"].Status != StatusOK {
		t.Fatalf("sandbox check = %+v, want ok", byName["sandbox"])
	}
	if byName["notify"].Status != StatusOK {
		t.Fatalf("notify check = %+v, want ok", byName["notify"])
	}
	if byName["gh"].Status != StatusFail || byName["agent"].Status != StatusFail {
		t.Fatalf("expected missing gh and agent to fail, got gh=%+v agent=%+v", byName["gh"], byName["agent"])
	}

	formatted := FormatReport(report)
	if !strings.Contains(formatted, "[OK]") || !strings.Contains(formatted, "[FAIL]") {
		t.Fatalf("unexpected formatted report:\n%s", formatted)
	}
}

func TestDoctorReportsNoFailuresWhenCommandsExist(t *testing.T) {
	cfg := config.Config{
		LogDir:        t.TempDir(),
		WorkspaceRoot: t.TempDir(),
		GitCommand:    "git",
		GHCommand:     "git", // Use git as a guaranteed PATH executable to test zero-failure path.
		Agent:         "dsh",
		DSHCommand:    "git",
		Profiles:      config.BuiltinProfiles(),
		Sandbox:       config.SandboxConfig{Mode: "off"},
		Repos: []config.RepoTarget{
			{
				Repo:       "acme/backend",
				BaseBranch: "main",
				Routes:     []config.RouteConfig{{Label: "agent-task", Profile: "general"}},
			},
		},
	}

	report := Run(context.Background(), cfg, Options{SkipRemote: true})
	if report.HasFailures() {
		t.Fatalf("expected zero failures, got:\n%s", FormatReport(report))
	}
}
