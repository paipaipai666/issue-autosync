package config

import (
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func TestReleaseSyncProfileStartsUnattended(t *testing.T) {
	profile, ok := BuiltinProfiles()["release-sync"]
	if !ok {
		t.Fatal("builtin profile release-sync is missing")
	}
	if profile.Mode != ProfileModeGeneral {
		t.Fatalf("release-sync mode = %q, want general", profile.Mode)
	}
	if !profile.ShouldAllowMajor() {
		t.Fatal("release-sync must allow a major task to start without an approval node")
	}
	if workflow.HasApproval(profile.Nodes) {
		t.Fatal("release-sync must not pause before the work: the draft pull request is the approval gate")
	}
	if !workflow.HasEvidenceRun(profile.Nodes) {
		t.Fatal("release-sync must record an evidence run")
	}
	if err := workflow.Validate(profile.Nodes, profile.Outcome, "dsh"); err != nil {
		t.Fatalf("release-sync does not validate: %v", err)
	}
	if !strings.Contains(strings.Join(profile.VerifyCommands, "\n"), "vps:check") {
		t.Fatalf("release-sync gate = %v, want the VPS-safe gate", profile.VerifyCommands)
	}
	if profile.ImplTimeout <= 0 {
		t.Fatalf("release-sync impl timeout = %v, want a long budget", profile.ImplTimeout)
	}
}

func TestReleaseSyncReviewsEveryFocus(t *testing.T) {
	profile := BuiltinProfiles()["release-sync"]
	focuses := map[string]bool{}
	for _, node := range profile.Nodes {
		if node.Focus != "" {
			focuses[node.Focus] = true
		}
	}
	for _, want := range []string{"runtime", "port", "evidence"} {
		if !focuses[want] {
			t.Fatalf("release-sync has no %q reviewer", want)
		}
	}
}

func TestAllowMajorNeedsAVerificationGate(t *testing.T) {
	if _, err := normalizeProfile("custom", ProfileConfig{Mode: ProfileModeGeneral, AllowMajor: boolPtr(true)}); err == nil {
		t.Fatal("allow_major without any gate must be rejected")
	} else if !strings.Contains(err.Error(), "verification gate") {
		t.Fatalf("error = %v, want it to name the missing verification gate", err)
	}
	if _, err := normalizeProfile("custom", ProfileConfig{
		Mode:           ProfileModeGeneral,
		AllowMajor:     boolPtr(true),
		VerifyCommands: []string{"true"},
	}); err != nil {
		t.Fatalf("allow_major with verify_commands must be accepted: %v", err)
	}
}

func TestAllowMajorLoadsFromConfig(t *testing.T) {
	profile, err := overlayRawProfile(
		"custom",
		ProfileConfig{Mode: ProfileModeGeneral, VerifyCommands: []string{"true"}},
		rawProfileConfig{AllowMajor: boolPtr(true)},
		"dsh",
	)
	if err != nil {
		t.Fatalf("overlayRawProfile() error = %v", err)
	}
	if !profile.ShouldAllowMajor() {
		t.Fatal("allow_major in the config file must reach the profile")
	}
}
