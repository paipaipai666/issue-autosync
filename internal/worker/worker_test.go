package worker

import (
	"testing"

	"github.com/paipaipai666/pstack-autosync/internal/gh"
)

func TestSessionIDFromOutput(t *testing.T) {
	output := `{"type":"status","phase":"turn_start"}
{"type":"session","sessionId":"session-a7e4e66a-d4cb-4936-8e27-d83585e250db","cwd":"/repo"}
{"type":"final","text":"ok"}`
	if got := sessionIDFromOutput(output); got != "session-a7e4e66a-d4cb-4936-8e27-d83585e250db" {
		t.Fatalf("sessionIDFromOutput() = %q", got)
	}
	if got := sessionIDFromOutput(`{"type":"status"}`); got != "" {
		t.Fatalf("sessionIDFromOutput() = %q, want empty", got)
	}
}

func TestFindDecisionReply(t *testing.T) {
	comments := []gh.Comment{
		{Body: "starting", AuthorAssociation: "OWNER"},
		{Body: "## decision\n\n<!-- dsh-decision -->\n\n<!-- dsh-worker -->", AuthorAssociation: "OWNER"},
		{Body: "worker note\n\n<!-- dsh-worker -->", AuthorAssociation: "OWNER"},
		{Body: "1A", AuthorAssociation: "OWNER"},
	}
	answer, ok := FindDecisionReply(comments)
	if !ok || answer != "1A" {
		t.Fatalf("FindDecisionReply() = %q, %v; want 1A, true", answer, ok)
	}
}

func TestFindDecisionReplyIgnoresNonMaintainer(t *testing.T) {
	comments := []gh.Comment{
		{Body: "## decision\n\n<!-- dsh-decision -->", AuthorAssociation: "OWNER"},
		{Body: "1A", AuthorAssociation: "CONTRIBUTOR"},
	}
	if answer, ok := FindDecisionReply(comments); ok {
		t.Fatalf("FindDecisionReply() accepted a contributor reply: %q", answer)
	}
}

func TestFindDecisionReplyWithoutDecision(t *testing.T) {
	if answer, ok := FindDecisionReply([]gh.Comment{{Body: "1A", AuthorAssociation: "OWNER"}}); ok {
		t.Fatalf("FindDecisionReply() found a reply without a decision: %q", answer)
	}
}
