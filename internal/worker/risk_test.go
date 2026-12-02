package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gates"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/version"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func labels(names ...string) []gh.Label {
	out := make([]gh.Label, 0, len(names))
	for _, name := range names {
		out = append(out, gh.Label{Name: name})
	}
	return out
}

func TestTaskRiskLabelsOnlyRaiseTheVersionDelta(t *testing.T) {
	issue := gh.Issue{Labels: labels("risk:major")}
	meta := metadata.IssueMetadata{Current: "1.0.0", Latest: "1.0.1"}
	if got := taskRisk(issue, meta); got != version.LevelMajor {
		t.Fatalf("taskRisk() = %q, want the label to raise a patch delta", got)
	}
}

func TestTaskRiskLabelsCannotLowerTheVersionDelta(t *testing.T) {
	issue := gh.Issue{Labels: labels("risk:patch")}
	meta := metadata.IssueMetadata{Current: "1.0.0", Latest: "2.0.0"}
	if got := taskRisk(issue, meta); got != version.LevelMajor {
		t.Fatalf("taskRisk() = %q, want the major delta to survive a risk:patch label", got)
	}
}

func TestTaskRiskReadsTheVersionDelta(t *testing.T) {
	issue := gh.Issue{}
	meta := metadata.IssueMetadata{Current: "0.2.2-rc.5", Latest: "1.0.0"}
	if got := taskRisk(issue, meta); got != version.LevelMajor {
		t.Fatalf("taskRisk() = %q, want major", got)
	}
}

func TestTaskRiskDefaultsToPatch(t *testing.T) {
	if got := taskRisk(gh.Issue{}, metadata.IssueMetadata{}); got != version.LevelPatch {
		t.Fatalf("taskRisk() = %q, want patch when nothing says otherwise", got)
	}
}

func TestTaskRiskIgnoresLabelsThatAreNotARiskLevel(t *testing.T) {
	issue := gh.Issue{Labels: labels("risk:critical", "risk")}
	meta := metadata.IssueMetadata{Current: "1.0.0", Latest: "1.0.1"}
	if got := taskRisk(issue, meta); got != version.LevelPatch {
		t.Fatalf("taskRisk() = %q, want the version delta to decide", got)
	}
}

func runRiskyTask(t *testing.T, profile config.ProfileConfig, issue gh.Issue) (*fakeRepoGH, *fakeAgent) {
	t.Helper()
	return runRiskyTaskWithMode(t, profile, issue, gates.ModeEnforce)
}

func runRiskyTaskWithMode(t *testing.T, profile config.ProfileConfig, issue gh.Issue, mode gates.Mode) (*fakeRepoGH, *fakeAgent) {
	t.Helper()
	cfg, target := testTargetConfig(t)
	cfg.Profiles["custom"] = profile
	target.Routes = []config.RouteConfig{{Label: "agent-task", Profile: "custom"}}
	target.AllowInRepoConfig = false
	cfg.Repos = []config.RepoTarget{target}
	cfg.GateMode = mode

	fakeGH := newFakeRepoGH()
	fakeGH.addIssue(issue)
	ws := newFakeWorkspace(t.TempDir())
	ws.setupHook = nil
	ws.diffStatVal = " internal/x.go | 2 +-\n 1 file changed"
	ag := &fakeAgent{sessionID: "sess-1"}
	w := &Worker{
		Config:    cfg,
		GH:        fakeGH,
		Workspace: ws,
		Agent:     ag,
		VerifyRunner: func(_ context.Context, _ string, _ execx.Options) (execx.Result, error) {
			return execx.Result{Stdout: "ok"}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) },
	}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("a handled task outcome must not crash the run: %v", err)
	}
	return fakeGH, ag
}

func commentsOf(fakeGH *fakeRepoGH, number int) string {
	var text strings.Builder
	for _, comment := range fakeGH.comments[number] {
		text.WriteString(comment.Body)
		text.WriteString("\n")
	}
	return text.String()
}

func TestMajorRiskWithoutApprovalIsRefusedBeforeTheAgent(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
		},
	}
	fakeGH, ag := runRiskyTask(t, profile, gh.Issue{Number: 92, Title: "升级", Body: "go", Labels: labels("agent-task", "risk:major")})

	if len(ag.calls) != 0 {
		t.Fatalf("agent calls = %d, want none: a major change must not start without an approval node", len(ag.calls))
	}
	if !gh.HasLabel(fakeGH.issues[92], "auto-sync-failed") {
		t.Fatalf("the task must be marked failed, labels = %+v", fakeGH.issues[92].Labels)
	}
	text := commentsOf(fakeGH, 92)
	for _, want := range []string{"risk: major", "approval"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the refusal must mention %q, got %q", want, text)
		}
	}
}

func TestMajorRiskStopsAtTheApprovalNode(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
			{ID: "confirm", Type: workflow.NodeApproval, Question: "确认可以开 PR 吗？"},
		},
	}
	fakeGH, ag := runRiskyTask(t, profile, gh.Issue{Number: 93, Title: "升级", Body: "go", Labels: labels("agent-task", "risk:major")})

	if len(ag.calls) != 1 {
		t.Fatalf("agent calls = %d, want the implementation run before the pause", len(ag.calls))
	}
	if !gh.HasLabel(fakeGH.issues[93], "needs-human") {
		t.Fatalf("the paused task must wait for a human, labels = %+v", fakeGH.issues[93].Labels)
	}
	if len(fakeGH.prs) != 0 {
		t.Fatalf("no PR must be opened before the approval, got %+v", fakeGH.prs)
	}
	if text := commentsOf(fakeGH, 93); !strings.Contains(text, "确认可以开 PR 吗？") {
		t.Fatalf("the approval question must be posted, got %q", text)
	}
}

func TestGateObserveRecordsTheRefusalWithoutFailing(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
		},
	}
	fakeGH, ag := runRiskyTaskWithMode(t, profile, gh.Issue{Number: 95, Title: "升级", Body: "go", Labels: labels("agent-task", "risk:major")}, gates.ModeObserve)

	if len(ag.calls) != 1 {
		t.Fatalf("agent calls = %d, want the task to run in observe mode", len(ag.calls))
	}
	if gh.HasLabel(fakeGH.issues[95], "auto-sync-failed") {
		t.Fatalf("observe must not fail the task, labels = %+v", fakeGH.issues[95].Labels)
	}
	if text := commentsOf(fakeGH, 95); !strings.Contains(text, "would have been refused") {
		t.Fatalf("observe must record what it would have blocked, got %q", text)
	}
}

func TestGateOffSkipsTheMajorCheck(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
		},
	}
	fakeGH, ag := runRiskyTaskWithMode(t, profile, gh.Issue{Number: 96, Title: "升级", Body: "go", Labels: labels("agent-task", "risk:major")}, gates.ModeOff)

	if len(ag.calls) != 1 {
		t.Fatalf("agent calls = %d, want off to leave the task alone", len(ag.calls))
	}
	if text := commentsOf(fakeGH, 96); strings.Contains(text, "would have been refused") {
		t.Fatalf("off must stay quiet, got %q", text)
	}
}

func TestMajorRiskRunsWhenTheProfileAllowsAnUnattendedStart(t *testing.T) {
	allow := true
	profile := config.ProfileConfig{
		Mode:           config.ProfileModeGeneral,
		Outcome:        workflow.OutcomeDraftPR,
		AllowMajor:     &allow,
		VerifyCommands: []string{"echo ok"},
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
		},
	}
	fakeGH, ag := runRiskyTask(t, profile, gh.Issue{Number: 97, Title: "上游换代", Body: "go", Labels: labels("agent-task", "risk:major")})

	if len(ag.calls) != 1 {
		t.Fatalf("agent calls = %d, want the run to start without an approval node", len(ag.calls))
	}
	if gh.HasLabel(fakeGH.issues[97], "auto-sync-failed") {
		t.Fatalf("allow_major must not fail the task, labels = %+v", fakeGH.issues[97].Labels)
	}
	if len(fakeGH.prs) != 1 {
		t.Fatalf("expected the draft PR to be the approval gate, got %+v", fakeGH.prs)
	}
}

func TestThePullRequestStatesTheRisk(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:    config.ProfileModeGeneral,
		Outcome: workflow.OutcomeDraftPR,
		Nodes: []workflow.Node{
			{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial},
			{ID: "gate", Type: workflow.NodeRun, Run: []string{"echo ok"}, Evidence: true},
		},
	}
	fakeGH, _ := runRiskyTask(t, profile, gh.Issue{Number: 94, Title: "小改", Body: "go", Labels: labels("agent-task", "risk:minor")})

	if len(fakeGH.prs) != 1 {
		t.Fatalf("expected one PR, got %+v", fakeGH.prs)
	}
	if !strings.Contains(fakeGH.prs[0].Body, "- Risk: minor") {
		t.Fatalf("the PR body must state the risk tier:\n%s", fakeGH.prs[0].Body)
	}
}
