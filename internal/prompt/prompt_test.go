package prompt

import (
	"strings"
	"testing"
)

func TestInitialIncludesTask(t *testing.T) {
	got := Initial(Options{
		IssueNumber: 12,
		Current:     "0.15.36",
		Latest:      "0.15.42",
		Commit:      "abc123",
	})
	for _, fragment := range []string{"Issue: #12", "0.15.36 to 0.15.42", "abc123", "Do not commit, push"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("initial prompt missing %q:\n%s", fragment, got)
		}
	}
	if strings.Contains(got, ".dsh-task-log.md") {
		t.Fatalf("initial prompt unexpectedly contains task-log instructions:\n%s", got)
	}
}

func TestContinueIncludesAnswer(t *testing.T) {
	got := Continue(ContinueOptions{
		Options: Options{IssueNumber: 7, Current: "1.0.0", Latest: "1.0.1"},
		Answers: "1A",
	})
	for _, fragment := range []string{"Issue: #7", "The maintainer answered", "1A", "Resume from the current workspace state"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("continue prompt missing %q:\n%s", fragment, got)
		}
	}
}

func TestReviewIsSeparate(t *testing.T) {
	got := Review(ReviewOptions{
		Options:    Options{IssueNumber: 9, Current: "0.15.42", Latest: "0.15.43", Commit: "abc123"},
		BaseBranch: "fork/main",
	})
	for _, fragment := range []string{"independent reviewer", "origin/fork/main", "stale documentation", "Do not modify `.dsh-task-log.md`"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("review prompt missing %q:\n%s", fragment, got)
		}
	}
	if strings.Contains(got, "Procedure:") {
		t.Fatalf("review prompt unexpectedly contains the implementation procedure:\n%s", got)
	}
}

func TestTaskLogIsSeparate(t *testing.T) {
	got := TaskLog(TaskLogOptions{IssueNumber: 3, Current: "1.0.0", Latest: "1.0.1"})
	for _, fragment := range []string{"maintainer task log", ".dsh-task-log.md", "## Environment", "## Obstacles", "## Better approaches", "## Harness"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("task-log prompt missing %q:\n%s", fragment, got)
		}
	}
	if strings.Contains(got, "Procedure:") {
		t.Fatalf("task-log prompt unexpectedly contains the implementation procedure:\n%s", got)
	}
}
