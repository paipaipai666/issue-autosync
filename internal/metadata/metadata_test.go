package metadata

import (
	"strings"
	"testing"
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
