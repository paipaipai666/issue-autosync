package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
)

func runGatedTask(t *testing.T, issueNumber int, worktreeConfig string, baseConfig string) []string {
	t.Helper()
	cfg, target := testTargetConfig(t)
	cfg.Profiles["gated"] = config.ProfileConfig{
		Mode:           config.ProfileModeGeneral,
		VerifyCommands: []string{"echo server"},
	}
	target.Routes = []config.RouteConfig{{Label: "agent-task", Profile: "gated"}}
	target.AllowInRepoConfig = true
	cfg.Repos = []config.RepoTarget{target}

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: issueNumber,
		Title:  "Gate the task",
		Body:   "Run the gate.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/1",
	})

	ws := newFakeWorkspace(t.TempDir())
	ws.diffStatVal = " config.go | 5 +++--\n 1 file changed"
	ws.setupHook = nil
	if worktreeConfig != "" {
		ws.setupHook = func(_ int, wtDir string) {
			_ = os.MkdirAll(filepath.Join(wtDir, ".github"), 0o755)
			_ = os.WriteFile(filepath.Join(wtDir, ".github", "issue-autosync.jsonc"), []byte(worktreeConfig), 0o644)
		}
	}
	clearInRepoConfig(ws)
	if baseConfig != "" {
		setInRepoConfig(ws, baseConfig)
	}

	var verifyCalls []string
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     &fakeAgent{sessionID: "sess-1"},
		VerifyRunner: func(_ context.Context, script string, _ execx.Options) (execx.Result, error) {
			verifyCalls = append(verifyCalls, script)
			return execx.Result{Stdout: "ok", ExitCode: 0}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	return verifyCalls
}

func TestInRepoConfigOnlyOnTheWorktreeIsIgnored(t *testing.T) {
	verifyCalls := runGatedTask(t, 81, `{"verify_commands":["echo fake"]}`, "")

	if len(verifyCalls) != 2 || verifyCalls[0] != "echo server" || verifyCalls[1] != "echo server" {
		t.Fatalf("verify calls = %v, want the baseline and server gate; a config that exists only in the worktree must not weaken it", verifyCalls)
	}
}

func TestInRepoConfigFromTheBaseBranchIsHonoured(t *testing.T) {
	verifyCalls := runGatedTask(t, 82, "", `{"verify_commands":["echo base"]}`)

	if len(verifyCalls) != 2 || verifyCalls[0] != "echo base" || verifyCalls[1] != "echo base" {
		t.Fatalf("verify calls = %v, want the baseline and the base-branch override", verifyCalls)
	}
}
