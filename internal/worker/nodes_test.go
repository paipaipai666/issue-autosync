package worker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func runWorkflowProfile(t *testing.T, profile config.ProfileConfig, issueNumber int) (*fakeRepoGH, *fakeWorkspace, *fakeAgent, []string) {
	t.Helper()
	return runWorkflowProfileWith(t, profile, issueNumber, true)
}

func runWorkflowProfileWith(t *testing.T, profile config.ProfileConfig, issueNumber int, inRepo bool) (*fakeRepoGH, *fakeWorkspace, *fakeAgent, []string) {
	t.Helper()
	cfg, target := testTargetConfig(t)
	cfg.Profiles["custom"] = profile
	target.Routes = []config.RouteConfig{{Label: "agent-task", Profile: "custom"}}
	cfg.Repos = []config.RepoTarget{target}

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{
		Number: issueNumber,
		Title:  "Custom workflow",
		Body:   "Drive this task with my own nodes.",
		Labels: []gh.Label{{Name: "agent-task"}},
		URL:    "https://github.com/acme/backend/issues/1",
	})
	ws := newFakeWorkspace(t.TempDir())
	ws.diffStatVal = " config.go | 5 +++--\n 1 file changed"
	ws.setupHook = nil
	if inRepo {
		target.AllowInRepoConfig = true
		cfg.Repos = []config.RepoTarget{target}
		ws.setupHook = func(_ int, wtDir string) {
			_ = os.MkdirAll(filepath.Join(wtDir, ".github"), 0o755)
			_ = os.WriteFile(filepath.Join(wtDir, ".github", "issue-autosync.jsonc"), []byte(`{"verify_commands":["echo ok"]}`), 0o644)
		}
	} else {
		target.AllowInRepoConfig = false
		cfg.Repos = []config.RepoTarget{target}
	}
	ag := &fakeAgent{sessionID: "sess-1"}
	var verifyCalls []string
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, script string, _ execx.Options) (execx.Result, error) {
			verifyCalls = append(verifyCalls, script)
			return execx.Result{Stdout: "ok", ExitCode: 0}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	return fakeGH, ws, ag, verifyCalls
}

func TestWorkflowNodesDriveTheRun(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "draft", Type: workflow.NodeAgent, Prompt: "请按我定的流程实现这个任务。"},
			{ID: "check", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		},
	}
	fakeGH, ws, ag, verifyCalls := runWorkflowProfile(t, profile, 71)

	if len(ag.calls) != 1 {
		t.Fatalf("agent calls = %d, want exactly the one declared agent node", len(ag.calls))
	}
	if !strings.Contains(ag.calls[0].Prompt, "请按我定的流程实现这个任务。") {
		t.Fatalf("agent prompt = %q, want the node prompt", ag.calls[0].Prompt)
	}
	if len(verifyCalls) != 1 || verifyCalls[0] != "go test ./..." {
		t.Fatalf("verify calls = %v, want the command declared on the run node", verifyCalls)
	}
	if !ws.committed[71] {
		t.Fatal("the workflow should commit its result")
	}
	prs := fakeGH.prs
	if len(prs) != 1 {
		t.Fatalf("pull requests = %d, want 1", len(prs))
	}
	if !strings.Contains(prs[0].Body, "go test ./...") || !strings.Contains(prs[0].Body, "## Verification") {
		t.Fatalf("PR body missing recorded evidence:\n%s", prs[0].Body)
	}
}

func TestWorkflowNodesSatisfyTheGateRequirement(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "draft", Type: workflow.NodeAgent, Prompt: "实现任务。"},
			{ID: "check", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		},
	}
	fakeGH, ws, _, _ := runWorkflowProfileWith(t, profile, 74, false)

	if !ws.committed[74] {
		t.Fatalf("a workflow with its own evidence run must not be refused for lacking verify_commands; labels=%v", fakeGH.issues[74].Labels)
	}
}

func TestWorkflowNodesWithoutEvidenceRunAreRefused(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "draft", Type: workflow.NodeAgent, Prompt: "实现任务。"},
			{ID: "review", Type: workflow.NodeAgent, Preset: workflow.PresetReview},
		},
	}
	fakeGH, ws, ag, _ := runWorkflowProfileWith(t, profile, 75, false)

	if len(ag.calls) != 0 {
		t.Fatalf("a workflow with no evidence run must be refused before the agent starts, got %d calls", len(ag.calls))
	}
	if ws.committed[75] {
		t.Fatalf("a workflow with no evidence run must not land")
	}
	if !slices.ContainsFunc(fakeGH.issues[75].Labels, func(l gh.Label) bool { return l.Name == "auto-sync-failed" }) {
		t.Fatalf("expected auto-sync-failed, got %v", fakeGH.issues[75].Labels)
	}
}

func TestWorkflowApprovalPausesBeforeLanding(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "draft", Type: workflow.NodeAgent, Prompt: "实现任务。"},
			{ID: "check", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
			{ID: "confirm", Type: workflow.NodeApproval, Question: "确认可以落地吗？"},
		},
	}
	fakeGH, ws, _, _ := runWorkflowProfile(t, profile, 72)

	if ws.committed[72] {
		t.Fatal("an approval pause must not commit")
	}
	if prs := fakeGH.prs; len(prs) != 0 {
		t.Fatalf("pull requests = %d, want none while the approval is pending", len(prs))
	}
	if !gh.HasLabel(fakeGH.issues[72], "needs-human") {
		t.Fatalf("labels = %v, want needs-human", fakeGH.issues[72].Labels)
	}
	joined := commentBodies(fakeGH.comments[72])
	if !strings.Contains(joined, "确认可以落地吗？") {
		t.Fatalf("comments missing the approval question:\n%s", joined)
	}
	if !strings.Contains(fakeGH.issues[72].Body, `"pending":"confirm"`) {
		t.Fatalf("issue body missing the checkpoint:\n%s", fakeGH.issues[72].Body)
	}
}

func TestWorkflowOutcomeNoneSkipsPullRequest(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeNone,
		Nodes: []workflow.Node{
			{ID: "draft", Type: workflow.NodeAgent, Prompt: "只做分析，不开 PR。"},
		},
	}
	fakeGH, ws, _, _ := runWorkflowProfile(t, profile, 73)

	if ws.committed[73] {
		t.Fatal("outcome none must not commit")
	}
	if prs := fakeGH.prs; len(prs) != 0 {
		t.Fatalf("pull requests = %d, want none for outcome none", len(prs))
	}
	if !gh.HasLabel(fakeGH.issues[73], "auto-sync-done") {
		t.Fatalf("labels = %v, want auto-sync-done", fakeGH.issues[73].Labels)
	}
}

func commentBodies(comments []gh.Comment) string {
	bodies := make([]string, 0, len(comments))
	for _, item := range comments {
		bodies = append(bodies, item.Body)
	}
	return strings.Join(bodies, "\n")
}
