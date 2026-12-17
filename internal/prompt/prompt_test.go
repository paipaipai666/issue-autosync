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
	for _, fragment := range []string{"maintainer task log", ".dsh-task-log.md", "## Environment", "## Obstacles", "## Better approaches", "## Harness", "## Findings", "Category:", "Owner:"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("task-log prompt missing %q:\n%s", fragment, got)
		}
	}
	if strings.Contains(got, "Procedure:") {
		t.Fatalf("task-log prompt unexpectedly contains the implementation procedure:\n%s", got)
	}
}

func TestGeneralPrompts(t *testing.T) {
	initial := BuildInitial(TaskPromptOptions{
		Mode:            "general",
		Repo:            "acme/backend",
		BaseBranch:      "main",
		IssueNumber:     42,
		IssueTitle:      "Fix nil pointer in config loader",
		IssueBody:       "Calling Load() with an empty file panics.",
		MaintainerNotes: []MaintainerNote{{Author: "alice", Body: "Add a regression test too."}},
		ReadFiles:       []string{"AGENTS.md", "CONTRIBUTING.md"},
		Instructions:    []string{"1. Inspect config package.", "2. Return an explicit error."},
		VerifyCommands:  []string{"go test ./..."},
	})
	for _, fragment := range []string{
		"Repository: acme/backend",
		"Issue: #42 — Fix nil pointer in config loader",
		"<issue_body>",
		"Calling Load() with an empty file panics.",
		"<maintainer_notes>",
		"@alice: Add a regression test too.",
		"CONTRIBUTING.md",
		"`go test ./...`",
	} {
		if !strings.Contains(initial, fragment) {
			t.Fatalf("general BuildInitial missing %q:\n%s", fragment, initial)
		}
	}

	cont := BuildContinue(TaskPromptOptions{
		Mode:        "general",
		IssueNumber: 42,
		IssueTitle:  "Fix nil pointer",
		IssueBody:   "Empty file panics.",
		Answers:     "1B",
	})
	if !strings.Contains(cont, "1B") || !strings.Contains(cont, "Empty file panics.") {
		t.Fatalf("general BuildContinue missing context:\n%s", cont)
	}

	rev := BuildReview(TaskPromptOptions{
		Mode:               "general",
		BaseBranch:         "main",
		IssueNumber:        42,
		IssueTitle:         "Fix nil pointer",
		ReadFiles:          []string{"port/AGENTS.md"},
		ReviewInstructions: []string{"Verify all error messages start lowercase."},
		TaskLogReport:      "task-log report: 2 logs, 1 finding, 1 signature\n- [environment] pnpm exec vp check (exit 134) x2",
	})
	if !strings.Contains(rev, "origin/main") || !strings.Contains(rev, "port/AGENTS.md") || !strings.Contains(rev, "Verify all error messages start lowercase.") || !strings.Contains(rev, "task-log report") || !strings.Contains(rev, "exit 134") {
		t.Fatalf("general BuildReview missing content:\n%s", rev)
	}

	fix := BuildVerifyFix(TaskPromptOptions{
		Mode:           "general",
		IssueNumber:    42,
		IssueTitle:     "Fix nil pointer",
		VerifyFailure:  "FAIL TestLoadEmpty",
		ForbiddenPaths: []string{".github/workflows/"},
	})
	if !strings.Contains(fix, "FAIL TestLoadEmpty") || !strings.Contains(fix, "deterministic verification gate") {
		t.Fatalf("BuildVerifyFix missing content:\n%s", fix)
	}
	if !strings.Contains(fix, "forbidden_paths") || !strings.Contains(fix, ".github/workflows/") {
		t.Fatalf("BuildVerifyFix missing forbidden path guidance:\n%s", fix)
	}

	tlog := BuildTaskLog(TaskPromptOptions{
		Mode:        "general",
		IssueNumber: 42,
		IssueTitle:  "Fix nil pointer",
		Agent:       "pi",
	})
	if !strings.Contains(tlog, "pi --version") || !strings.Contains(tlog, "## Harness") || !strings.Contains(tlog, "## Findings") || !strings.Contains(tlog, "Category:") {
		t.Fatalf("general BuildTaskLog missing content:\n%s", tlog)
	}
}

func TestInvestigateAndPRFeedbackPrompts(t *testing.T) {
	inv := BuildInitial(TaskPromptOptions{
		Mode:        "investigate",
		Repo:        "acme/backend",
		IssueNumber: 77,
		IssueTitle:  "Why does cache miss spike?",
		IssueBody:   "Latency jumps every hour.",
	})
	for _, frag := range []string{"read-only analysis mode", ".dsh-report.md", "Do NOT modify tracked source files", "Latency jumps every hour."} {
		if !strings.Contains(inv, frag) {
			t.Fatalf("investigate prompt missing %q:\n%s", frag, inv)
		}
	}

	prPrompt := BuildPRFeedback(TaskPromptOptions{
		Mode:        "general",
		Repo:        "acme/backend",
		BaseBranch:  "main",
		IssueNumber: 42,
		PRNumber:    105,
		PRTitle:     "Fix #42: empty config",
		PRFeedback:  "[config.go:18] @alice: Wrap error with %w.",
	})
	for _, frag := range []string{"Pull Request: #105", "Related Issue: #42", "<pr_review_feedback>", "Wrap error with %w.", "origin/main"} {
		if !strings.Contains(prPrompt, frag) {
			t.Fatalf("BuildPRFeedback missing %q:\n%s", frag, prPrompt)
		}
	}
}
