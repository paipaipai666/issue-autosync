package config

import (
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func TestBuiltinProfilesCarryTheDshUpgradeWorkflow(t *testing.T) {
	profile, ok := BuiltinProfiles()["dsh-upgrade"]
	if !ok {
		t.Fatal("builtin profile dsh-upgrade is missing")
	}
	if profile.Outcome != workflow.OutcomeDraftPR {
		t.Fatalf("dsh-upgrade outcome = %q, want draft_pr", profile.Outcome)
	}
	if err := workflow.Validate(profile.Nodes, profile.Outcome, "dsh"); err != nil {
		t.Fatalf("dsh-upgrade does not validate: %v", err)
	}
	if !workflow.HasApproval(profile.Nodes) {
		t.Fatal("dsh-upgrade must stop for a human before landing")
	}
	if !workflow.HasEvidenceRun(profile.Nodes) {
		t.Fatal("dsh-upgrade must record an evidence run")
	}
	if len(profile.VerifyCommands) == 0 {
		t.Fatal("dsh-upgrade must declare the gate it runs")
	}
	if !strings.Contains(strings.Join(profile.VerifyCommands, "\n"), "vps:check") {
		t.Fatalf("dsh-upgrade gate = %v, want the VPS-safe gate", profile.VerifyCommands)
	}
}

func TestDshUpgradeReviewsEveryFocus(t *testing.T) {
	profile := BuiltinProfiles()["dsh-upgrade"]
	focuses := map[string]bool{}
	for _, node := range profile.Nodes {
		if node.Focus != "" {
			focuses[node.Focus] = true
		}
	}
	for _, want := range []string{"runtime", "port", "evidence"} {
		if !focuses[want] {
			t.Fatalf("dsh-upgrade has no %q reviewer", want)
		}
	}
}

func TestDshUpgradeAutoHasNoApprovalAndKeepsTheGate(t *testing.T) {
	profile, ok := BuiltinProfiles()["dsh-upgrade-auto"]
	if !ok {
		t.Fatal("builtin profile dsh-upgrade-auto is missing")
	}
	if profile.Outcome != workflow.OutcomeDraftPR {
		t.Fatalf("dsh-upgrade-auto outcome = %q, want draft_pr", profile.Outcome)
	}
	if err := workflow.Validate(profile.Nodes, profile.Outcome, "dsh"); err != nil {
		t.Fatalf("dsh-upgrade-auto does not validate: %v", err)
	}
	if workflow.HasApproval(profile.Nodes) {
		t.Fatal("dsh-upgrade-auto must not stop for an approval")
	}
	if !workflow.HasEvidenceRun(profile.Nodes) {
		t.Fatal("dsh-upgrade-auto must record an evidence run")
	}
	instructions := strings.Join(profile.Instructions, "\n")
	if !strings.Contains(instructions, "rc channel only") {
		t.Fatalf("dsh-upgrade-auto does not state the rc-only baseline: %s", instructions)
	}
	if !strings.Contains(instructions, "scripts/dsh-version.mjs") {
		t.Fatalf("dsh-upgrade-auto does not point CI at the catalog: %s", instructions)
	}
	if strings.Contains(instructions, "CI install version") {
		t.Fatalf("dsh-upgrade-auto still tells the agent to edit CI: %s", instructions)
	}
	if reviews := strings.Join(profile.ReviewInstructions, "\n"); strings.Contains(reviews, "CI install version") {
		t.Fatalf("dsh-upgrade-auto reviewers still expect a CI pin: %s", reviews)
	}
}

func TestDshBugfixProfileKeepsTheReleaseSurfaceClosed(t *testing.T) {
	profile, ok := BuiltinProfiles()["dsh-bugfix"]
	if !ok {
		t.Fatal("builtin profile dsh-bugfix is missing")
	}
	if len(profile.VerifyCommands) == 0 || !strings.Contains(strings.Join(profile.VerifyCommands, "\n"), "vps:check") {
		t.Fatalf("dsh-bugfix gate = %v, want vps:check", profile.VerifyCommands)
	}
	joined := strings.Join(profile.ForbiddenPaths, "\n")
	for _, want := range []string{"package.json", "pnpm-workspace.yaml", ".github/workflows/"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("dsh-bugfix does not forbid %s: %v", want, profile.ForbiddenPaths)
		}
	}
	if !strings.Contains(strings.Join(profile.Instructions, "\n"), "regression test") {
		t.Fatalf("dsh-bugfix does not require a regression test: %v", profile.Instructions)
	}
}
