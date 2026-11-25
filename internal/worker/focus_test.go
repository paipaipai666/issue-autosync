package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gates"
	"github.com/paipaipai666/issue-autosync/internal/gh"
)

func narrowReviewConfig(t *testing.T) (config.Config, *fakeRepoGH, *fakeWorkspace) {
	t.Helper()
	cfg, _ := testTargetConfig(t)
	profile := cfg.Profiles["general"]
	profile.VerifyCommands = []string{"echo ok"}
	profile.RunReview = boolPointer(true)
	profile.RunTaskLog = boolPointer(false)
	cfg.Profiles["general"] = profile
	cfg.GitCommand = "git"

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 91, Title: "Narrow review", Body: "Do the thing.", Labels: []gh.Label{{Name: "agent-task"}}})
	ws := newFakeWorkspace(t.TempDir())
	clearInRepoConfig(ws)
	return cfg, fakeGH, ws
}

func boolPointer(value bool) *bool { return &value }

func initGitWorktree(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "worker@example.com"}, {"config", "user.name", "worker"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestNarrowReviewerThatEditsTheTreeFailsTheTask(t *testing.T) {
	cfg, fakeGH, ws := narrowReviewConfig(t)
	ws.setupHook = func(_ int, dir string) { initGitWorktree(t, dir) }
	ag := &fakeAgent{handler: func(_ int, call agentCall) (execx.Result, error) {
		if strings.Contains(call.Prompt, "Narrow focus: dependency and runtime drift") {
			if err := os.WriteFile(filepath.Join(call.Options.Dir, "added.go"), []byte("package main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(call.Prompt, "Narrow focus:") {
			return execx.Result{Stdout: "<findings>none</findings>"}, nil
		}
		return execx.Result{}, nil
	}}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}

	err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("a handled task failure must not crash the run: %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[91], "auto-sync-failed") {
		t.Fatalf("the task must be marked failed, labels = %+v", fakeGH.issues[91].Labels)
	}
	if len(fakeGH.prs) != 0 {
		t.Fatalf("no PR must be opened, got %+v", fakeGH.prs)
	}
	var failure string
	for _, comment := range fakeGH.comments[91] {
		failure += comment.Body
	}
	if !strings.Contains(failure, "reviewers report findings instead of editing") {
		t.Fatalf("the failure comment must explain the narrow reviewer rule, got %q", failure)
	}
}

func TestNarrowReviewerEditsAreRecordedWhenObserving(t *testing.T) {
	cfg, fakeGH, ws := narrowReviewConfig(t)
	cfg.GateMode = gates.ModeObserve
	ws.setupHook = func(_ int, dir string) { initGitWorktree(t, dir) }
	ag := &fakeAgent{handler: func(_ int, call agentCall) (execx.Result, error) {
		if strings.Contains(call.Prompt, "Narrow focus: dependency and runtime drift") {
			if err := os.WriteFile(filepath.Join(call.Options.Dir, "added.go"), []byte("package main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(call.Prompt, "Narrow focus:") {
			return execx.Result{Stdout: "<findings>none</findings>"}, nil
		}
		return execx.Result{}, nil
	}}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if gh.HasLabel(fakeGH.issues[91], "auto-sync-failed") {
		t.Fatalf("observe must not fail the task, labels = %+v", fakeGH.issues[91].Labels)
	}
	if len(fakeGH.prs) != 1 {
		t.Fatalf("observe must let the task land, got %+v", fakeGH.prs)
	}
	var text string
	for _, comment := range fakeGH.comments[91] {
		text += comment.Body
	}
	if !strings.Contains(text, "would have failed") {
		t.Fatalf("observe must record the hit, got %q", text)
	}
}

func TestNarrowReviewerWithAnUnreadableBlockFailsTheTask(t *testing.T) {
	cfg, fakeGH, ws := narrowReviewConfig(t)
	ag := &fakeAgent{handler: func(_ int, call agentCall) (execx.Result, error) {
		if strings.Contains(call.Prompt, "Narrow focus: dependency and runtime drift") {
			return execx.Result{Stdout: "<findings>\n- **high** `internal/x.go:12` — the export disappeared\n</findings>"}, nil
		}
		return execx.Result{}, nil
	}}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("a handled task failure must not crash the run: %v", err)
	}
	if !gh.HasLabel(fakeGH.issues[91], "auto-sync-failed") {
		t.Fatalf("an unreadable review must fail the task, labels = %+v", fakeGH.issues[91].Labels)
	}
	var failure string
	for _, comment := range fakeGH.comments[91] {
		failure += comment.Body
	}
	if !strings.Contains(failure, "printed no readable findings") {
		t.Fatalf("the failure comment must say the review could not be read, got %q", failure)
	}
	if len(fakeGH.prs) != 0 {
		t.Fatalf("no PR must be opened, got %+v", fakeGH.prs)
	}
}

func TestFindingsReachTheApplierAndThePullRequest(t *testing.T) {
	cfg, fakeGH, ws := narrowReviewConfig(t)
	ag := &fakeAgent{handler: func(_ int, call agentCall) (execx.Result, error) {
		if strings.Contains(call.Prompt, "Narrow focus: dependency and runtime drift") {
			return execx.Result{Stdout: "<findings>\n- severity: high\n  file: internal/x.go:12\n  claim: removed export X\n  proof: go build failed\n</findings>"}, nil
		}
		if strings.Contains(call.Prompt, "Narrow focus:") {
			return execx.Result{Stdout: "<findings>none</findings>"}, nil
		}
		return execx.Result{}, nil
	}}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}

	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	var applier string
	for _, call := range ag.calls {
		if strings.Contains(call.Prompt, "applying the findings of independent reviewers") {
			applier = call.Prompt
		}
	}
	if applier == "" {
		t.Fatal("the apply-review node never ran")
	}
	if !strings.Contains(applier, "removed export X") {
		t.Fatalf("the applier must see the finding, got:\n%s", applier)
	}
	if len(fakeGH.prs) != 1 {
		t.Fatalf("expected one PR, got %+v", fakeGH.prs)
	}
	body := fakeGH.prs[0].Body
	for _, want := range []string{"### Review findings", "**high**", "internal/x.go:12", "removed export X"} {
		if !strings.Contains(body, want) {
			t.Fatalf("PR body is missing %q:\n%s", want, body)
		}
	}
}
