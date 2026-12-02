package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/agent"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
)

func initPRHead(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitWorktree(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "--no-verify", "-m", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

type mergeFixture struct {
	cfg    config.Config
	target config.RepoTarget
	gh     *fakeRepoGH
	ws     *fakeWorkspace
	agent  *fakeAgent
	sha    string
}

func newMergeFixture(t *testing.T, mode string, risk string) *mergeFixture {
	t.Helper()
	cfg, target := testTargetConfig(t)
	target.Automerge = config.AutomergeConfig{
		Mode:           mode,
		MaxRisk:        "patch",
		RequireLabel:   "automerge",
		MergeMethod:    "squash",
		MaxFiles:       40,
		MaxLines:       1500,
		ForbiddenPaths: []string{".github/workflows/"},
		Recheck:        false,
		Review:         true,
		MaxPerRun:      3,
	}
	cfg.Repos = []config.RepoTarget{target}

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(gh.Issue{Number: 1, Title: "Fix the thing", Body: "Do the thing.", State: "OPEN"})
	ws := newFakeWorkspace(t.TempDir())
	sha := initPRHead(t, filepath.Join(ws.root, "pr-10"))

	body := "Automated task for issue #1.\n\n- Risk: " + risk + "\n\n" +
		metadata.RenderPRMetadata(metadata.PRMetadata{Issue: 1, Profile: "general", Branch: "auto/issue-1", Risk: risk})
	fakeGH.openPRs = []gh.PullRequest{{
		Number:           10,
		URL:              "https://github.com/acme/backend/pull/10",
		Title:            "Fix #1: Fix the thing",
		Body:             body,
		IsDraft:          true,
		HeadRefName:      "auto/issue-1",
		BaseRefName:      "main",
		State:            "OPEN",
		HeadRefOID:       sha,
		Mergeable:        "MERGEABLE",
		MergeStateStatus: "DRAFT",
		Labels:           []gh.Label{{Name: "automerge"}},
		Files:            []gh.PRFile{{Path: "app.go", Additions: 1, Deletions: 0}},
	}}

	agent := &fakeAgent{handler: func(_ int, _ agentCall) (execx.Result, error) {
		return execx.Result{Stdout: "<findings>none</findings>"}, nil
	}}
	return &mergeFixture{cfg: cfg, target: target, gh: fakeGH, ws: ws, agent: agent, sha: sha}
}

func (fixture *mergeFixture) run(t *testing.T) *Worker {
	t.Helper()
	w := &Worker{
		Config:    fixture.cfg,
		GH:        fixture.gh,
		Workspace: fixture.ws,
		Agent:     fixture.agent,
		Now:       func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) },
	}
	if err := w.ProcessTargetPRMerge(context.Background(), fixture.target, 10); err != nil {
		t.Fatalf("ProcessTargetPRMerge() error = %v", err)
	}
	return w
}

func (fixture *mergeFixture) comments() string {
	var body strings.Builder
	for _, comment := range fixture.gh.comments[10] {
		body.WriteString(comment.Body)
	}
	return body.String()
}

func TestMergePipelineMergesAReviewedPatchAtTheReviewedSHA(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	fixture.run(t)

	if fixture.gh.mergeSHA != fixture.sha {
		t.Fatalf("merged SHA = %q, want %q", fixture.gh.mergeSHA, fixture.sha)
	}
	if fixture.gh.mergeMethod != "squash" {
		t.Fatalf("merge method = %q, want squash", fixture.gh.mergeMethod)
	}
	if len(fixture.agent.calls) != 1 {
		t.Fatalf("agent calls = %d, want one merge review", len(fixture.agent.calls))
	}
	if !strings.Contains(fixture.agent.calls[0].Prompt, "independent merge reviewer") {
		t.Fatalf("agent did not receive the merge review prompt:\n%s", fixture.agent.calls[0].Prompt)
	}
	if !gh.PRHasLabel(fixture.gh.openPRs[0], "auto-merged") {
		t.Fatalf("merged PR labels = %+v", fixture.gh.openPRs[0].Labels)
	}
	if !strings.Contains(fixture.comments(), "已自动合并") {
		t.Fatalf("missing merge comment:\n%s", fixture.comments())
	}
	if !fixture.ws.prCleaned[10] {
		t.Fatal("PR worktree was not cleaned up")
	}
}

func TestMergePipelineBlocksWithoutRunningTheAgent(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "minor")
	fixture.run(t)

	if len(fixture.agent.calls) != 0 {
		t.Fatalf("agent ran %d time(s) on a blocked PR", len(fixture.agent.calls))
	}
	if fixture.gh.mergeSHA != "" {
		t.Fatalf("blocked PR was merged at %q", fixture.gh.mergeSHA)
	}
	if !strings.Contains(fixture.comments(), "risk minor exceeds the allowed patch") {
		t.Fatalf("block comment missing the risk reason:\n%s", fixture.comments())
	}
	if !gh.PRHasLabel(fixture.gh.openPRs[0], "auto-merge-blocked") {
		t.Fatalf("blocked PR labels = %+v", fixture.gh.openPRs[0].Labels)
	}
}

func TestMergePipelineBlocksOnHighFindings(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	fixture.agent.handler = func(_ int, _ agentCall) (execx.Result, error) {
		return execx.Result{Stdout: `<findings>
- severity: high
  file: app.go:1
  claim: the change does nothing
  proof: read app.go
</findings>`}, nil
	}
	fixture.run(t)

	if fixture.gh.mergeSHA != "" {
		t.Fatalf("PR with high findings was merged at %q", fixture.gh.mergeSHA)
	}
	if !strings.Contains(fixture.comments(), "the change does nothing") {
		t.Fatalf("findings were not posted:\n%s", fixture.comments())
	}
	if !gh.PRHasLabel(fixture.gh.openPRs[0], "auto-merge-blocked") {
		t.Fatalf("blocked PR labels = %+v", fixture.gh.openPRs[0].Labels)
	}
}

func TestMergePipelineObserveModeRecordsWithoutMerging(t *testing.T) {
	fixture := newMergeFixture(t, "observe", "patch")
	fixture.run(t)

	if fixture.gh.mergeSHA != "" {
		t.Fatalf("observe mode merged at %q", fixture.gh.mergeSHA)
	}
	if !fixture.gh.openPRs[0].IsDraft {
		t.Fatal("observe mode changed the draft state")
	}
	if !strings.Contains(fixture.comments(), "自动合并观察") {
		t.Fatalf("missing observe comment:\n%s", fixture.comments())
	}
	if len(fixture.agent.calls) != 1 {
		t.Fatalf("observe mode ran %d reviews, want one", len(fixture.agent.calls))
	}
}

func TestMergePipelineSkipsAHeadThatMovedBeforeReview(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	fixture.gh.openPRs[0].HeadRefOID = strings.Repeat("a", 40)
	fixture.run(t)

	if len(fixture.agent.calls) != 0 {
		t.Fatalf("agent reviewed a tree that was not the reported head")
	}
	if fixture.gh.mergeSHA != "" {
		t.Fatalf("moved head was merged at %q", fixture.gh.mergeSHA)
	}
	if strings.Contains(fixture.comments(), "自动合并审查未通过") {
		t.Fatalf("a transient head move must not leave a block comment:\n%s", fixture.comments())
	}
}

func TestMergePipelineIgnoresAPRWithoutTheOptInLabel(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	fixture.gh.openPRs[0].Labels = nil
	fixture.run(t)

	if len(fixture.agent.calls) != 0 || fixture.gh.mergeSHA != "" {
		t.Fatal("a PR without the automerge label was processed")
	}
	if fixture.comments() != "" {
		t.Fatalf("an unlabeled PR should be left alone, got:\n%s", fixture.comments())
	}
}
func TestMergeReviewCanUseADifferentAgent(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	fixture.target.Automerge.ReviewAgent = "pi"
	fixture.cfg.Repos = []config.RepoTarget{fixture.target}
	reviewer := &fakeAgent{handler: func(_ int, _ agentCall) (execx.Result, error) {
		return execx.Result{Stdout: "<findings>none</findings>"}, nil
	}}
	w := &Worker{
		Config:    fixture.cfg,
		GH:        fixture.gh,
		Workspace: fixture.ws,
		Agent:     fixture.agent,
		AgentForName: func(name string) (agent.Runner, error) {
			if name != "pi" {
				t.Fatalf("AgentForName(%q), want pi", name)
			}
			return reviewer, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) },
	}
	if err := w.ProcessTargetPRMerge(context.Background(), fixture.target, 10); err != nil {
		t.Fatalf("ProcessTargetPRMerge() error = %v", err)
	}
	if len(fixture.agent.calls) != 0 || len(reviewer.calls) != 1 {
		t.Fatalf("implementer calls = %d, reviewer calls = %d; want 0 and 1", len(fixture.agent.calls), len(reviewer.calls))
	}
}

func TestObserveModeDoesNotReviewTheSameHeadTwice(t *testing.T) {
	fixture := newMergeFixture(t, "observe", "patch")
	fixture.run(t)
	fixture.run(t)

	if len(fixture.agent.calls) != 1 {
		t.Fatalf("observe mode ran %d reviews for one head, want one", len(fixture.agent.calls))
	}
	if strings.Count(fixture.comments(), "自动合并观察") != 1 {
		t.Fatalf("observe comment was posted more than once:\n%s", fixture.comments())
	}
}

func TestSweepQueuesALabeledPRForMerge(t *testing.T) {
	fixture := newMergeFixture(t, "enforce", "patch")
	w := &Worker{
		Config:    fixture.cfg,
		GH:        fixture.gh,
		Workspace: fixture.ws,
		Agent:     fixture.agent,
		Now:       func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) },
	}
	if err := w.RunSweepUnlocked(context.Background()); err != nil {
		t.Fatalf("RunSweepUnlocked() error = %v", err)
	}
	if fixture.gh.mergeSHA != fixture.sha {
		t.Fatalf("sweep did not merge the labeled PR (merged SHA %q)", fixture.gh.mergeSHA)
	}
}

func TestPullRequestBodyRecordsTheChannel(t *testing.T) {
	cfg, target := testTargetConfig(t)
	worker := &Worker{Config: cfg, Workspace: newFakeWorkspace(t.TempDir())}
	issue := gh.Issue{Number: 5, Title: "Upgrade DSH", URL: "https://github.com/acme/backend/issues/5"}
	meta := metadata.IssueMetadata{Current: "0.2.2-rc.5", Latest: "0.2.2-rc.6"}
	body := worker.renderIssuePRBody(context.Background(), target, issue, meta, config.BuiltinProfiles()["general"], t.TempDir(), "auto/issue-5", nil)
	if !strings.Contains(body, "- Channel: rc -> rc") {
		t.Fatalf("PR body does not state the channel:\n%s", body)
	}
	if !strings.Contains(body, `"channel":"rc"`) || !strings.Contains(body, `"previous_channel":"rc"`) {
		t.Fatalf("PR metadata does not carry the channel:\n%s", body)
	}
}

func TestAutomergeLabelIsCopiedFromTheIssueToThePR(t *testing.T) {
	cfg, ghClient, ws := narrowReviewConfig(t)
	target := cfg.Repos[0]
	target.Automerge = config.AutomergeConfig{
		Mode:            "observe",
		MaxRisk:         "patch",
		RequireLabel:    "automerge",
		MergeMethod:     "squash",
		MaxFiles:        40,
		MaxLines:        1500,
		ForbiddenPaths:  []string{".github/workflows/"},
		AllowedChannels: []string{"stable", "rc"},
		Recheck:         false,
		Review:          true,
		MaxPerRun:       3,
	}
	cfg.Repos = []config.RepoTarget{target}
	issue := ghClient.issues[91]
	issue.Labels = append(issue.Labels, gh.Label{Name: "automerge"})
	ghClient.addIssue(issue)

	agent := &fakeAgent{}
	worker := &Worker{
		Config:    cfg,
		GH:        ghClient,
		Workspace: ws,
		Agent:     agent,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{Stdout: "ok"}, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) },
	}
	if err := worker.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(ghClient.prs) != 1 {
		t.Fatalf("draft PRs = %d, want one", len(ghClient.prs))
	}
	if !gh.PRHasLabel(ghClient.prs[0], "automerge") {
		t.Fatalf("PR labels = %+v, want the issue opt-in copied", ghClient.prs[0].Labels)
	}
}
