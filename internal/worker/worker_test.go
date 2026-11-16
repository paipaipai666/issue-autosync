package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paipaipai666/pstack-autosync/internal/config"
	"github.com/paipaipai666/pstack-autosync/internal/gh"
	"github.com/paipaipai666/pstack-autosync/internal/metadata"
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

func TestPromoteTaskLog(t *testing.T) {
	workspace := t.TempDir()
	worker := &Worker{Config: config.Config{Workspace: workspace}}
	if err := os.WriteFile(filepath.Join(workspace, ".dsh-task-log.md"), []byte("# Task log\n\nNothing notable.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := worker.promoteTaskLog(metadata.IssueMetadata{Latest: "0.15.42"}, 7, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(workspace, "docs", "fork", "task-logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Name(), "pstack-0.15.42-issue-7.md") {
		t.Fatalf("unexpected task log entries: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".dsh-task-log.md")); !os.IsNotExist(err) {
		t.Fatalf("source task log still exists: %v", err)
	}
}

func TestPromoteTaskLogSkipsEmpty(t *testing.T) {
	workspace := t.TempDir()
	worker := &Worker{Config: config.Config{Workspace: workspace}}
	if err := os.WriteFile(filepath.Join(workspace, ".dsh-task-log.md"), []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := worker.promoteTaskLog(metadata.IssueMetadata{Latest: "0.15.42"}, 8, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".dsh-task-log.md")); !os.IsNotExist(err) {
		t.Fatalf("empty task log was not removed: %v", err)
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
