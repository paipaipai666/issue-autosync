package prompt

import (
	"strings"
	"testing"
)

func TestFocusNamesAreStable(t *testing.T) {
	got := FocusNames()
	want := []string{"runtime", "port", "evidence"}
	if len(got) != len(want) {
		t.Fatalf("focus names = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("focus names = %v, want %v", got, want)
		}
	}
}

func TestLookupFocusRejectsUnknownNames(t *testing.T) {
	if _, ok := LookupFocus("runtime"); !ok {
		t.Fatal("runtime must be a known focus")
	}
	if _, ok := LookupFocus("everything"); ok {
		t.Fatal("an unknown focus must not resolve")
	}
}

func TestBuildReviewNarrowsToTheFocus(t *testing.T) {
	opts := TaskPromptOptions{Repo: "acme/backend", BaseBranch: "fork/main", IssueNumber: 7, Focus: "runtime"}
	text := BuildReview(opts)
	runtime, _ := LookupFocus("runtime")
	port, _ := LookupFocus("port")
	for _, line := range runtime.Lines {
		if !strings.Contains(text, line) {
			t.Fatalf("runtime prompt is missing its own line %q", line)
		}
	}
	for _, line := range port.Lines {
		if strings.Contains(text, line) {
			t.Fatalf("runtime prompt must not carry the port checklist line %q", line)
		}
	}
}

func TestBuildReviewFocusOnlyReports(t *testing.T) {
	text := BuildReview(TaskPromptOptions{Repo: "acme/backend", BaseBranch: "fork/main", IssueNumber: 7, Focus: "port"})
	for _, want := range []string{
		"Do not modify, create, or delete any file",
		"<findings>",
		"</findings>",
		"severity: high|medium|low",
		"proof:",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("a narrow review prompt must contain %q, got:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Fix concrete problems directly in the working tree.") {
		t.Fatal("a narrow reviewer must not be told to fix the tree")
	}
}

func TestBuildReviewWithoutFocusKeepsFixing(t *testing.T) {
	text := BuildReview(TaskPromptOptions{Repo: "acme/backend", BaseBranch: "fork/main", IssueNumber: 7})
	if !strings.Contains(text, "Fix concrete problems directly in the working tree.") {
		t.Fatal("the wide reviewer still fixes the tree")
	}
	if strings.Contains(text, "<findings>") {
		t.Fatal("the wide reviewer does not report findings")
	}
}
