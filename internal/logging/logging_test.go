package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewForRepoAndWriter(t *testing.T) {
	dir := t.TempDir()
	logger, err := NewForRepo(dir, "owner/repo", 42)
	if err != nil {
		t.Fatalf("NewForRepo() error = %v", err)
	}
	logger.Printf("started issue")
	if _, err := logger.Writer().Write([]byte("stream line\n")); err != nil {
		t.Fatalf("Writer().Write() error = %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "issue-owner-repo-42-") {
		t.Fatalf("unexpected log entries: %+v", entries)
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "started issue") || !strings.Contains(text, "stream line") {
		t.Fatalf("log contents missing expected lines:\n%s", text)
	}
}

func TestCleanupOldLogsPreservesTaskLogsAndRecent(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	oldLog := filepath.Join(dir, "issue-1-old.log")
	newLog := filepath.Join(dir, "issue-2-new.log")
	otherFile := filepath.Join(dir, "notes.txt")
	taskLogDir := filepath.Join(dir, "task-logs")
	taskLogFile := filepath.Join(taskLogDir, "2026-01-01-issue-1.md")

	if err := os.MkdirAll(taskLogDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{oldLog, newLog, otherFile, taskLogFile} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	oldTime := now.Add(-40 * 24 * time.Hour)
	newTime := now.Add(-2 * 24 * time.Hour)
	if err := os.Chtimes(oldLog, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(taskLogFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newLog, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	removed, err := CleanupOldLogs(dir, 30, now)
	if err != nil {
		t.Fatalf("CleanupOldLogs() error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Fatalf("oldLog should have been removed: %v", err)
	}
	for _, keep := range []string{newLog, otherFile, taskLogFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}
