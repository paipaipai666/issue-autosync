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
