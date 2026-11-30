package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

var progressStages = []string{
	"准备隔离工作区",
	"执行自动化任务",
	"独立代码审查",
	"确定性验证门禁",
	"提交并创建草稿 PR",
	"远端检查",
}

func startProgress(t *testing.T) (*progressTracker, *fakeRepoGH, *time.Time) {
	t.Helper()
	fake := newFakeRepoGH()
	clock := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	tracker := newProgressTracker(fake, "acme/repo", 7, "pstack-sync", "auto/issue-7", progressStages, nil, func() time.Time {
		return clock
	})
	tracker.Start(context.Background())
	return tracker, fake, &clock
}

func progressBody(fake *fakeRepoGH) string {
	return fake.comments[7][0].Body
}

func TestProgressIgnoresAStageThatIsNotPlanned(t *testing.T) {
	tracker, fake, _ := startProgress(t)
	tracker.Advance(context.Background(), "远端检查修复")

	body := progressBody(fake)
	if !strings.Contains(body, "🔄 准备隔离工作区") {
		t.Fatalf("an unknown stage must leave the current stage active, got:\n%s", body)
	}
	if strings.Contains(body, "✅") {
		t.Fatalf("an unknown stage must not close the current stage, got:\n%s", body)
	}
}

func TestProgressAdvancesAndTimesThePreviousStage(t *testing.T) {
	tracker, fake, clock := startProgress(t)
	*clock = clock.Add(2 * time.Minute)
	tracker.Advance(context.Background(), "执行自动化任务")

	body := progressBody(fake)
	for _, want := range []string{"✅ 准备隔离工作区 (2m0s)", "🔄 执行自动化任务"} {
		if !strings.Contains(body, want) {
			t.Fatalf("progress comment must contain %q, got:\n%s", want, body)
		}
	}
}

func TestProgressIgnoresARepeatedStage(t *testing.T) {
	tracker, fake, clock := startProgress(t)
	*clock = clock.Add(time.Minute)
	tracker.Advance(context.Background(), "执行自动化任务")
	updates := fake.updateCount
	*clock = clock.Add(time.Minute)
	tracker.Advance(context.Background(), "执行自动化任务")

	if fake.updateCount != updates {
		t.Fatalf("advancing to the active stage again must not rewrite the comment (updates %d -> %d)", updates, fake.updateCount)
	}
}

func TestProgressSkipsStagesItNeverEnters(t *testing.T) {
	tracker, fake, clock := startProgress(t)
	*clock = clock.Add(3 * time.Minute)
	tracker.Advance(context.Background(), "提交并创建草稿 PR")

	body := progressBody(fake)
	if !strings.Contains(body, "⏭️ 执行自动化任务") || !strings.Contains(body, "⏭️ 确定性验证门禁") {
		t.Fatalf("stages before the target must be skipped, got:\n%s", body)
	}
}

func TestBuildProgressStagesPlansTheRemoteCheck(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:           config.ProfileModeGeneral,
		VerifyCommands: []string{"go test ./..."},
		RunReview:      boolPtrConfig(true),
	}
	stages := buildProgressStages(profile)
	if stages[len(stages)-1] != "远端检查" {
		t.Fatalf("a profile that polls CI must plan the remote check stage, got %v", stages)
	}

	investigate := buildProgressStages(config.ProfileConfig{Mode: config.ProfileModeInvestigate})
	for _, stage := range investigate {
		if stage == "远端检查" {
			t.Fatalf("investigate must not plan a remote check, got %v", investigate)
		}
	}
}

func TestProgressStageForMapsEveryNodeKind(t *testing.T) {
	cases := []struct {
		node workflow.Node
		want string
	}{
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetInitial}, "执行自动化任务"},
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetVerifyFix}, "确定性验证门禁"},
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetCIRepair}, "确定性验证门禁"},
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetReview}, "独立代码审查"},
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetApplyReview}, "独立代码审查"},
		{workflow.Node{Type: workflow.NodeAgent, Preset: workflow.PresetTaskLog}, "提交并创建草稿 PR"},
		{workflow.Node{Type: workflow.NodeRun}, "确定性验证门禁"},
		{workflow.Node{Type: workflow.NodeApproval}, "提交并创建草稿 PR"},
	}
	for _, c := range cases {
		if got := progressStageFor(c.node); got != c.want {
			t.Fatalf("progressStageFor(%s/%s) = %q, want %q", c.node.Type, c.node.Preset, got, c.want)
		}
	}
}

func boolPtrConfig(value bool) *bool {
	return &value
}
