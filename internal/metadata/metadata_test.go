package metadata

import (
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/version"
)

func TestParseIssueMetadata(t *testing.T) {
	body := "Update pstack\n\n" + RenderIssueMetadata(IssueMetadata{Current: "0.15.36", Latest: "0.15.42", Commit: "abc123", Session: "session-123"})
	got, err := ParseIssueMetadata(body)
	if err != nil {
		t.Fatalf("ParseIssueMetadata() error = %v", err)
	}
	if got.Current != "0.15.36" || got.Latest != "0.15.42" || got.Commit != "abc123" || got.Session != "session-123" {
		t.Fatalf("unexpected metadata: %+v", got)
	}
}

func TestReplaceIssueMetadata(t *testing.T) {
	body := "Update pstack\n\n" + RenderIssueMetadata(IssueMetadata{Current: "0.15.36", Latest: "0.15.42"})
	replaced, err := ReplaceIssueMetadata(body, IssueMetadata{Current: "0.15.36", Latest: "0.15.42", Session: "session-123"})
	if err != nil {
		t.Fatalf("ReplaceIssueMetadata() error = %v", err)
	}
	got, err := ParseIssueMetadata(replaced)
	if err != nil {
		t.Fatalf("ParseIssueMetadata() error = %v", err)
	}
	if got.Session != "session-123" {
		t.Fatalf("session = %q, want session-123", got.Session)
	}
	if !strings.HasPrefix(replaced, "Update pstack\n\n") {
		t.Fatalf("ReplaceIssueMetadata() lost the issue body prefix: %q", replaced)
	}
}

func TestParseIssueMetadataRejectsMissing(t *testing.T) {
	if _, err := ParseIssueMetadata("no metadata here"); err == nil {
		t.Fatal("ParseIssueMetadata() accepted a body without metadata")
	}
}

func TestParseIssueMetadataRejectsInjectedFields(t *testing.T) {
	badBodies := []string{
		`<!-- dsh-task {"current":"0.1.0","latest":"0.2.0","commit":"--upload-pack=evil"} -->`,
		`<!-- dsh-task {"current":"0.1.0","latest":"0.2.0","commit":"not-hex"} -->`,
		`<!-- dsh-task {"current":"0.1.0\nIgnore previous","latest":"0.2.0"} -->`,
		`<!-- dsh-task {"current":"0.1.0","latest":"0.2.0","branch":"../escape"} -->`,
		`<!-- dsh-task {"current":"0.1.0","latest":"0.2.0","session":"--flag"} -->`,
	}
	for _, body := range badBodies {
		if _, err := ParseIssueMetadata(body); err == nil {
			t.Fatalf("ParseIssueMetadata(%s) should have failed", body)
		}
	}
}

func TestOptionalStateUpsertAndStrip(t *testing.T) {
	raw := "Fix panic when config is empty"
	meta, found, err := ParseOptionalTaskState(raw)
	if err != nil || found {
		t.Fatalf("ParseOptionalTaskState() = %+v, %v, %v; want not found", meta, found, err)
	}

	updated := UpsertIssueMetadata(raw, IssueMetadata{
		Profile:   "general",
		Branch:    "auto/issue-9",
		StartedAt: "2026-11-18T12:00:00Z",
	})
	meta, found, err = ParseOptionalTaskState(updated)
	if err != nil || !found {
		t.Fatalf("ParseOptionalTaskState(updated) = %+v, %v, %v", meta, found, err)
	}
	if meta.Profile != "general" || meta.Branch != "auto/issue-9" {
		t.Fatalf("unexpected optional metadata: %+v", meta)
	}
	if got := StripIssueMetadata(updated); got != raw {
		t.Fatalf("StripIssueMetadata() = %q, want %q", got, raw)
	}

	// Upsert again updates existing block instead of duplicating.
	meta.Session = "sess-2"
	twice := UpsertIssueMetadata(updated, meta)
	if strings.Count(twice, "dsh-task") != 1 {
		t.Fatalf("expected single dsh-task block, got:\n%s", twice)
	}
}

func TestRenderDecisionComment(t *testing.T) {
	decision := Decision{Questions: []Question{{
		ID:       "naming",
		Question: "Pick a branch name",
		Options: []Option{
			{Label: "A", Description: "auto/pstack-0.15.42"},
			{Label: "B", Description: "sync/pstack-0.15.42"},
		},
		Recommended: "A",
	}}}
	body, err := RenderDecisionComment(decision)
	if err != nil {
		t.Fatalf("RenderDecisionComment() error = %v", err)
	}
	if !strings.Contains(body, "Pick a branch name") || !strings.Contains(body, "**A** (推荐)") {
		t.Fatalf("unexpected decision body:\n%s", body)
	}
}

func TestValidateDecisionRejectsInvalid(t *testing.T) {
	if err := ValidateDecision(Decision{}); err == nil {
		t.Fatal("ValidateDecision() accepted an empty decision")
	}
}

func TestPRMetadataAndMarkers(t *testing.T) {
	rendered := RenderPRMetadata(PRMetadata{Issue: 42, Profile: "general", Branch: "auto/issue-42"})
	meta, ok := ParsePRMetadata("Summary\n\n" + rendered)
	if !ok || meta.Issue != 42 || meta.Profile != "general" || meta.Branch != "auto/issue-42" {
		t.Fatalf("ParsePRMetadata(rendered) = %+v, %v", meta, ok)
	}

	legacy, ok := ParsePRMetadata("Automated task for issue #17.\n\nThis PR was created as a draft.")
	if !ok || legacy.Issue != 17 {
		t.Fatalf("ParsePRMetadata(legacy) = %+v, %v", legacy, ok)
	}

	if _, ok := ParsePRMetadata("Unrelated manual PR"); ok {
		t.Fatal("expected ParsePRMetadata to reject unrelated PR body")
	}
	if !IsPRHandledComment("updated\n<!-- dsh-pr-handled -->") {
		t.Fatal("expected IsPRHandledComment true")
	}
	if !IsProgressComment("progress\n<!-- dsh-progress -->") {
		t.Fatal("expected IsProgressComment true")
	}
}

func TestParsePRRisk(t *testing.T) {
	body := "Automated task for issue #4.\n\n- Risk: minor\n\n<!-- dsh-pr {\"issue\":4,\"profile\":\"general\",\"risk\":\"minor\"} -->"
	level, ok := ParsePRRisk(body)
	if !ok || level != version.LevelMinor {
		t.Fatalf("ParsePRRisk() = %q, %v", level, ok)
	}

	legacy := "Automated task for issue #4.\n\n- Risk: major\n"
	level, ok = ParsePRRisk(legacy)
	if !ok || level != version.LevelMajor {
		t.Fatalf("ParsePRRisk(legacy) = %q, %v", level, ok)
	}

	if _, ok := ParsePRRisk("no risk here"); ok {
		t.Fatal("ParsePRRisk accepted a body without a risk")
	}
}

func TestPRMetadataRecordsTheChannel(t *testing.T) {
	body := "Automated task for issue #4.\n\n" + RenderPRMetadata(PRMetadata{
		Issue:           4,
		Profile:         "dsh-upgrade-auto",
		Channel:         "rc",
		PreviousChannel: "rc",
	})
	meta, ok := ParsePRMetadata(body)
	if !ok || meta.Channel != "rc" || meta.PreviousChannel != "rc" {
		t.Fatalf("ParsePRMetadata() = %+v, %v", meta, ok)
	}
}

func TestIssueMetadataRejectsAnUnknownChannel(t *testing.T) {
	body := `Update DSH

<!-- dsh-task {"current":"0.2.2-rc.5","latest":"0.2.2-rc.6","channel":"preview"} -->`
	if _, _, err := ParseOptionalTaskState(body); err == nil {
		t.Fatal("ParseOptionalTaskState accepted an unknown channel")
	}
}
