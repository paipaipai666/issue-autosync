package prompt

import (
	"strings"
	"testing"
)

func TestBuildIncludesTaskAndAnswers(t *testing.T) {
	got := Build(Options{
		IssueNumber: 12,
		Current:     "0.15.36",
		Latest:      "0.15.42",
		Commit:      "abc123",
		Answers:     "1A",
	})
	for _, fragment := range []string{"Issue: #12", "0.15.36 to 0.15.42", "abc123", "1A", "Do not commit, push", ".dsh-task-log.md"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("prompt missing %q:\n%s", fragment, got)
		}
	}
}

func TestBuildOmitsEmptyAnswers(t *testing.T) {
	got := Build(Options{IssueNumber: 1, Current: "1.0.0", Latest: "1.0.1"})
	if strings.Contains(got, "The maintainer answered") {
		t.Fatalf("prompt unexpectedly contains answer section:\n%s", got)
	}
}
