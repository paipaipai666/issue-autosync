package risk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func dshPolicy() Policy {
	return Policy{
		Profile:      "dsh-upgrade-auto",
		BranchPrefix: "auto/dsh-",
		Paths: Paths{
			Vendor:    []string{"pstack/**"},
			Docs:      []string{"docs/**", "**/*.md"},
			Meta:      []string{"package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "docs/fork/dsh-api-surface.json", "tests/fixtures/**"},
			Tests:     []string{"tests/**"},
			Allowed:   []string{"src/**", "runtime/**", "cordis.patch.yml", "package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "docs/**", "port/audit.lock.json", "port/audit.md"},
			Protected: []string{"scripts/**", ".github/**", "package.json", "pnpm-workspace.yaml", "docs/fork/dsh-api-surface.json"},
			Forbidden: []string{"pstack/**"},
			Security:  []string{"src/auth/**"},
		},
		Exempt: Exempt{
			Profiles: []string{"dsh-upgrade-auto"},
			Risk:     []string{"patch", "minor"},
			Paths:    []string{"package.json", "pnpm-workspace.yaml", "docs/fork/dsh-api-surface.json"},
		},
	}
}

func runOK(_ context.Context, _ string) (string, error) { return "", nil }

func TestPolicyForFallsBackToDefault(t *testing.T) {
	cfg := Config{Default: dshPolicy(), Policies: map[string]Policy{"dsh-upgrade-auto": dshPolicy()}}
	if got, ok := cfg.PolicyFor("dsh-upgrade-auto"); !ok || got.Profile != "dsh-upgrade-auto" {
		t.Fatalf("PolicyFor(dsh-upgrade-auto) = %+v, %v", got, ok)
	}
	if got, ok := cfg.PolicyFor("bug"); !ok || got.Profile != "bug" {
		t.Fatalf("PolicyFor(bug) = %+v, %v", got, ok)
	}
}

func TestGateExemptsOnlyTheDSHVersionFiles(t *testing.T) {
	policy := dshPolicy()
	meta := Meta{Profile: "dsh-upgrade-auto", Risk: "minor"}
	verdict := Gate(policy, []File{{Path: "package.json"}, {Path: "pnpm-workspace.yaml"}}, nil, meta, "gate-approved")
	if !verdict.Pass {
		t.Fatalf("Gate() = %+v, want exempt", verdict)
	}
	verdict = Gate(policy, []File{{Path: "scripts/check-dsh-pins.mjs"}}, nil, meta, "gate-approved")
	if verdict.Pass {
		t.Fatalf("Gate() = %+v, want red", verdict)
	}
	verdict = Gate(policy, []File{{Path: "scripts/check-dsh-pins.mjs"}}, []string{"gate-approved"}, meta, "gate-approved")
	if !verdict.Pass {
		t.Fatalf("Gate() = %+v, want approved", verdict)
	}
}

func pstackPolicy() Policy {
	return Policy{
		Profile:      "pstack-sync",
		BranchPrefix: "auto/pstack-",
		Paths: Paths{
			Vendor:    []string{"pstack/**"},
			Docs:      []string{"docs/**", "**/*.md", "port/audit.md"},
			Meta:      []string{"package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "port/audit.lock.json", "tests/fixtures/**", "upstream/**"},
			Tests:     []string{"tests/**"},
			Allowed:   []string{"src/**", "port/**", "runtime/**", "cordis.patch.yml", "docs/**", "package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml"},
			Protected: []string{"scripts/**", ".github/**", "vite.config.ts", "port/scan.mjs"},
		},
	}
}

func TestAssessSeparatesSmallAndHugePstackBumps(t *testing.T) {
	policy := pstackPolicy()
	small := Assess(context.Background(), policy, Meta{Profile: "pstack-sync", Risk: "patch"}, []File{
		{Path: "pnpm-workspace.yaml", Additions: 2, Deletions: 2},
		{Path: "pstack/plugin.json", Additions: 1, Deletions: 1},
		{Path: "port/patches/skills.md", Additions: 6, Deletions: 5},
	}, nil, "gate-approved", runOK)
	if small.Lane != "green" {
		t.Fatalf("small lane = %+v, want green", small)
	}
	huge := Assess(context.Background(), policy, Meta{Profile: "pstack-sync", Risk: "patch"}, []File{
		{Path: "pstack/statechart/scripts/lean/Foo.lean", Additions: 11283},
	}, nil, "gate-approved", runOK)
	if huge.Lane != "yellow" || huge.Depth != "deep" {
		t.Fatalf("huge lane = %+v, want yellow/deep", huge)
	}
	if !huge.Pass {
		t.Fatalf("huge Pass = false, want a deep yellow to pass the automated review")
	}
}

func TestAssessRequiresApprovalForProtectedAndMajor(t *testing.T) {
	policy := dshPolicy()
	files := []File{{Path: "scripts/check-dsh-pins.mjs", Additions: 2}}
	meta := Meta{Profile: "dsh-upgrade-auto", Risk: "patch"}
	if verdict := Assess(context.Background(), policy, meta, files, nil, "gate-approved", runOK); verdict.Pass {
		t.Fatalf("protected Assess() = %+v, want failure", verdict)
	}
	if verdict := Assess(context.Background(), policy, meta, files, []string{"gate-approved"}, "gate-approved", runOK); !verdict.Pass {
		t.Fatalf("approved Assess() = %+v, want pass", verdict)
	}
	major := Meta{Profile: "dsh-upgrade-auto", Risk: "major", Channel: "stable"}
	if verdict := Assess(context.Background(), policy, major, nil, nil, "gate-approved", runOK); verdict.Pass {
		t.Fatalf("major Assess() = %+v, want failure", verdict)
	}
}

func TestAssessFailsClosed(t *testing.T) {
	policy := dshPolicy()
	if verdict := Assess(context.Background(), policy, Meta{Profile: "dsh-upgrade-auto"}, nil, nil, "gate-approved", runOK); verdict.Pass {
		t.Fatalf("missing risk Assess() = %+v, want failure", verdict)
	}
	alpha := Assess(context.Background(), policy, Meta{Profile: "dsh-upgrade-auto", Risk: "minor", Channel: "alpha"}, nil, []string{"gate-approved"}, "gate-approved", runOK)
	if alpha.Pass {
		t.Fatalf("alpha Assess() = %+v, want failure even approved", alpha)
	}
}

func TestSignalsCanAddHardStopsAndDepth(t *testing.T) {
	policy := dshPolicy()
	policy.Signals = []Signal{{Name: "invariants", Command: "check {base} {head}", Output: "json", Failure: "fatal"}}
	payload, _ := json.Marshal(map[string]any{"hard_stops": []string{"workspace beyond pin"}, "deep": true})
	run := func(_ context.Context, command string) (string, error) {
		if !strings.Contains(command, "abc") {
			t.Fatalf("command %q lacks the base placeholder", command)
		}
		return string(payload), nil
	}
	verdict := Assess(context.Background(), policy, Meta{Profile: "dsh-upgrade-auto", Risk: "minor", Base: "abc", Head: "def"}, nil, nil, "gate-approved", run)
	if verdict.Pass || verdict.Lane != "red" || verdict.Depth != "deep" {
		t.Fatalf("signal Assess() = %+v, want red/deep failure", verdict)
	}
}

func TestMatchAnyHandlesDoubleStar(t *testing.T) {
	if !MatchAny([]string{"docs/**"}, "docs/fork/STATUS.md") {
		t.Fatal("docs/** did not match a nested file")
	}
	if MatchAny([]string{"docs/*.md"}, "docs/fork/STATUS.md") {
		t.Fatal("docs/*.md matched a nested file")
	}
}
