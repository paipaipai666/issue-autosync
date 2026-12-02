package merge

import (
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/version"
)

func cleanSnapshot() Snapshot {
	return Snapshot{
		State:            "OPEN",
		WorkerOwned:      true,
		BaseRefName:      "main",
		BaseBranch:       "main",
		HeadSHA:          "0123456789abcdef0123456789abcdef01234567",
		Risk:             version.LevelPatch,
		Labels:           []string{"automerge"},
		Mergeable:        "MERGEABLE",
		MergeStateStatus: "CLEAN",
		Checks:           []Check{{Name: "ci", Status: "completed", Conclusion: "success"}},
		Files:            []File{{Path: "internal/app.go", Additions: 10, Deletions: 2}},
	}
}

func cleanPolicy() Policy {
	return Policy{
		MaxRisk:        version.LevelPatch,
		RequireLabel:   "automerge",
		MaxFiles:       40,
		MaxLines:       1500,
		ForbiddenPaths: []string{".github/workflows/", "CODEOWNERS"},
	}
}

func TestEvaluateAllowsACleanPatch(t *testing.T) {
	decision := Evaluate(cleanPolicy(), cleanSnapshot())
	if !decision.Allow {
		t.Fatalf("clean patch blocked: %v", decision.Reasons)
	}
}

func TestEvaluateCollectsEveryBlocker(t *testing.T) {
	snap := cleanSnapshot()
	snap.State = "CLOSED"
	snap.CrossRepository = true
	snap.WorkerOwned = false
	snap.BaseRefName = "release"
	snap.Labels = nil
	snap.Risk = version.LevelMajor
	snap.ReviewDecision = "CHANGES_REQUESTED"
	snap.Mergeable = "CONFLICTING"
	snap.MergeStateStatus = "DIRTY"
	snap.Checks = []Check{
		{Name: "queued", Status: "queued"},
		{Name: "failed", Status: "completed", Conclusion: "failure"},
	}
	snap.Files = []File{{Path: ".github/workflows/release.yml", Additions: 1600, Deletions: 0}}

	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow {
		t.Fatal("a snapshot with every rule broken was allowed")
	}
	for _, want := range []string{
		"not open",
		"from a fork",
		"not opened by the worker",
		`base branch "release" is not "main"`,
		`missing the "automerge" label`,
		"risk major exceeds the allowed patch",
		"requested changes",
		"merge conflicts",
		"merge state \"DIRTY\" is not CLEAN",
		`check "queued" is queued`,
		`check "failed" concluded failure`,
		"exceed the limit of 1500",
		"forbidden path",
	} {
		if !contains(decision.Reasons, want) {
			t.Errorf("missing reason %q in %v", want, decision.Reasons)
		}
	}
}

func TestEvaluateAllowsADraftBeforeItIsMarkedReady(t *testing.T) {
	snap := cleanSnapshot()
	snap.IsDraft = true
	snap.MergeStateStatus = "DRAFT"
	decision := Evaluate(cleanPolicy(), snap)
	if !decision.Allow {
		t.Fatalf("draft blocked before review: %v", decision.Reasons)
	}
}

func TestEvaluateRequiresACompletedGreenCheck(t *testing.T) {
	for name, checks := range map[string][]Check{
		"missing": nil,
		"running": {{Name: "ci", Status: "in_progress"}},
		"failed":  {{Name: "ci", Status: "completed", Conclusion: "failure"}},
		"skipped": {{Name: "ci", Status: "completed", Conclusion: "skipped"}},
	} {
		t.Run(name, func(t *testing.T) {
			snap := cleanSnapshot()
			snap.Checks = checks
			decision := Evaluate(cleanPolicy(), snap)
			if name == "skipped" {
				if !decision.Allow {
					t.Fatalf("skipped check should not block: %v", decision.Reasons)
				}
				return
			}
			if decision.Allow {
				t.Fatalf("%s checks were allowed", name)
			}
		})
	}
}

func TestEvaluateBlocksAnUnknownRiskTier(t *testing.T) {
	for _, risk := range []version.Level{"", "urgent"} {
		snap := cleanSnapshot()
		snap.Risk = risk
		decision := Evaluate(cleanPolicy(), snap)
		if decision.Allow || !contains(decision.Reasons, "unknown") {
			t.Fatalf("risk %q was allowed: %v", risk, decision.Reasons)
		}
	}
}

func TestEvaluateBlocksAFileOutsideTheLimits(t *testing.T) {
	policy := cleanPolicy()
	policy.MaxFiles = 2
	snap := cleanSnapshot()
	snap.Files = []File{
		{Path: "a.go", Additions: 1},
		{Path: "b.go", Additions: 1},
		{Path: "c.go", Additions: 1},
	}
	decision := Evaluate(policy, snap)
	if decision.Allow || !contains(decision.Reasons, "3 changed files exceed the limit of 2") {
		t.Fatalf("file limit not applied: %v", decision.Reasons)
	}
}

func TestEvaluateTreatsABranchPrefixAsForbidden(t *testing.T) {
	snap := cleanSnapshot()
	snap.Files = []File{{Path: ".github/workflows/ci.yml", Additions: 1}}
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow || !contains(decision.Reasons, "forbidden path") {
		t.Fatalf("workflow change was allowed: %v", decision.Reasons)
	}
}

func TestEvaluateBlocksAnIncompleteFileList(t *testing.T) {
	snap := cleanSnapshot()
	snap.ChangedFiles = 3
	snap.Files = []File{{Path: "app.go", Additions: 1}}
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow || !contains(decision.Reasons, "file list is incomplete") {
		t.Fatalf("incomplete file list was allowed: %v", decision.Reasons)
	}
}

func TestEvaluateTreatsABareFilenameAsForbiddenAtAnyDepth(t *testing.T) {
	snap := cleanSnapshot()
	snap.Files = []File{{Path: ".github/CODEOWNERS", Additions: 1}}
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow || !contains(decision.Reasons, "forbidden path") {
		t.Fatalf("nested CODEOWNERS change was allowed: %v", decision.Reasons)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if strings.Contains(value, want) {
			return true
		}
	}
	return false
}

func TestEvaluateAllowsAnRCRelease(t *testing.T) {
	snap := cleanSnapshot()
	snap.Channel = version.ChannelRC
	snap.PreviousChannel = version.ChannelRC
	if decision := Evaluate(cleanPolicy(), snap); !decision.Allow {
		t.Fatalf("rc release blocked: %v", decision.Reasons)
	}
}

func TestEvaluateBlocksAlpha(t *testing.T) {
	snap := cleanSnapshot()
	snap.Channel = version.ChannelAlpha
	snap.PreviousChannel = version.ChannelAlpha
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow || !contains(decision.Reasons, "channel alpha is not eligible") {
		t.Fatalf("alpha release was allowed: %v", decision.Reasons)
	}
}

func TestEvaluateBlocksAChannelChange(t *testing.T) {
	snap := cleanSnapshot()
	snap.Channel = version.ChannelStable
	snap.PreviousChannel = version.ChannelRC
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow || !contains(decision.Reasons, "channel change rc -> stable requires a human") {
		t.Fatalf("channel promotion was allowed: %v", decision.Reasons)
	}
}

func TestEvaluateAllowsAChannelChangeWhenConfigured(t *testing.T) {
	policy := cleanPolicy()
	policy.AllowChannelChange = true
	snap := cleanSnapshot()
	snap.Channel = version.ChannelStable
	snap.PreviousChannel = version.ChannelRC
	if decision := Evaluate(policy, snap); !decision.Allow {
		t.Fatalf("configured channel promotion blocked: %v", decision.Reasons)
	}
}

func TestEvaluateBlocksAnUnknownChannel(t *testing.T) {
	snap := cleanSnapshot()
	snap.Channel = version.ChannelUnknown
	decision := Evaluate(cleanPolicy(), snap)
	if decision.Allow {
		t.Fatal("unknown channel was allowed")
	}
}
