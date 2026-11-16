package worker

import (
	"testing"

	"github.com/paipaipai666/pstack-autosync/internal/gh"
)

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
