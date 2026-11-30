package runlog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

func intPtr(value int) *int { return &value }

func writeEvents(t *testing.T, dir string, now time.Time, events []runlog.Event) {
	t.Helper()
	writer, err := runlog.NewWriter(dir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write(%s): %v", event.Type, err)
		}
	}
}

func TestLoadFoldsEventsIntoRuns(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	id := runlog.NewID("acme/widget", 42, start)
	writeEvents(t, dir, start, []runlog.Event{
		{
			Type: runlog.EventRunStarted, ID: id, Time: start,
			Repo: "acme/widget", Issue: 42, Profile: "general", Risk: "patch",
			Branch: "auto/fix-42", Worker: "host-1",
			LogFile: "/var/log/issue-autosync/issue-acme-widget-42-2026-11-30T09-00-00.log",
		},
		{Type: runlog.EventStepStarted, ID: id, Path: "implement", Node: "implement", NodeType: "agent", Time: start.Add(time.Second)},
		{Type: runlog.EventUsage, ID: id, Path: "implement", Usage: &runlog.Usage{Input: 100, Output: 20, Total: 120}, Time: start.Add(20 * time.Second)},
		{Type: runlog.EventStepFinished, ID: id, Path: "implement", Node: "implement", NodeType: "agent", Exit: intPtr(0), Duration: 30 * time.Second, Output: "implemented", Time: start.Add(31 * time.Second)},
		{Type: runlog.EventStepStarted, ID: id, Path: "repair[2].gate", Node: "gate", NodeType: "run", Attempt: 2, Time: start.Add(40 * time.Second)},
		{Type: runlog.EventStepFinished, ID: id, Path: "repair[2].gate", Node: "gate", NodeType: "run", Attempt: 2, Exit: intPtr(1), Duration: 5 * time.Second, Output: "FAIL", Time: start.Add(45 * time.Second)},
		{Type: runlog.EventRunFinished, ID: id, Status: runlog.StatusDone, Finished: start.Add(3 * time.Minute)},
	})

	runs, err := runlog.Load(dir, start.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	run := runs[0]
	if run.Status != runlog.StatusDone {
		t.Fatalf("status = %q, want done", run.Status)
	}
	if run.Repo != "acme/widget" || run.Issue != 42 || run.Profile != "general" {
		t.Fatalf("run identity = %+v", run)
	}
	if !strings.HasSuffix(run.LogFile, "issue-acme-widget-42-2026-11-30T09-00-00.log") {
		t.Fatalf("log file = %q", run.LogFile)
	}
	if len(run.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(run.Steps))
	}
	if run.Steps[1].Path != "repair[2].gate" || run.Steps[1].Attempt != 2 {
		t.Fatalf("second step = %+v", run.Steps[1])
	}
	if run.Steps[1].Exit == nil || *run.Steps[1].Exit != 1 {
		t.Fatalf("second step exit = %v, want 1", run.Steps[1].Exit)
	}
	if run.Steps[0].Duration != 30*time.Second {
		t.Fatalf("first step duration = %s", run.Steps[0].Duration)
	}
	if !run.HasUsage || run.Usage.Total != 120 {
		t.Fatalf("run usage = %+v, has = %v", run.Usage, run.HasUsage)
	}
	if run.Steps[0].Usage.Total != 120 {
		t.Fatalf("step usage = %+v", run.Steps[0].Usage)
	}
	if run.Finished.IsZero() {
		t.Fatal("finished time not recorded")
	}
}

func TestLoadMarksUnfinishedRunInterrupted(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	id := runlog.NewID("acme/widget", 7, start)
	writeEvents(t, dir, start, []runlog.Event{
		{Type: runlog.EventRunStarted, ID: id, Time: start, Repo: "acme/widget", Issue: 7, Profile: "general"},
		{Type: runlog.EventStepStarted, ID: id, Path: "implement", Node: "implement", NodeType: "agent", Time: start.Add(time.Second)},
	})

	runs, err := runlog.Load(dir, start.Add(-time.Hour))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(runs) != 1 || runs[0].Status != runlog.StatusInterrupted {
		t.Fatalf("runs = %+v, want one interrupted", runs)
	}
}

func TestLoadSkipsTornLine(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	id := runlog.NewID("acme/widget", 8, start)
	writeEvents(t, dir, start, []runlog.Event{
		{Type: runlog.EventRunStarted, ID: id, Time: start, Repo: "acme/widget", Issue: 8},
		{Type: runlog.EventRunFinished, ID: id, Status: runlog.StatusFailed, Finished: start.Add(time.Minute)},
	})
	path := filepath.Join(dir, "2026-11-30.jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := file.WriteString("{\"type\":\"run_finished\""); err != nil {
		t.Fatalf("write torn line: %v", err)
	}
	file.Close()

	runs, err := runlog.Load(dir, start.Add(-time.Hour))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(runs) != 1 || runs[0].Status != runlog.StatusFailed {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestLoadIgnoresFilesOlderThanWindow(t *testing.T) {
	dir := t.TempDir()
	old := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	writeEvents(t, dir, old, []runlog.Event{
		{Type: runlog.EventRunStarted, ID: runlog.NewID("acme/widget", 1, old), Time: old, Repo: "acme/widget", Issue: 1},
		{Type: runlog.EventRunFinished, ID: runlog.NewID("acme/widget", 1, old), Status: runlog.StatusDone, Finished: old.Add(time.Minute)},
	})

	runs, err := runlog.Load(dir, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("runs = %d, want 0 outside the window", len(runs))
	}
}

func TestCleanupRemovesExpiredDayFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	old := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	writeEvents(t, dir, old, []runlog.Event{{Type: runlog.EventRunStarted, ID: "old", Time: old}})
	writeEvents(t, dir, now, []runlog.Event{{Type: runlog.EventRunStarted, ID: "recent", Time: now}})
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatalf("write notes: %v", err)
	}

	removed, err := runlog.Cleanup(dir, 30, now)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-10-01.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("old day file still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-11-30.jsonl")); err != nil {
		t.Fatalf("recent day file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}

func TestNewIDIsURLSafeAndDistinct(t *testing.T) {
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	first := runlog.NewID("acme/widget", 42, start)
	second := runlog.NewID("acme/widget", 42, start.Add(time.Second))
	if strings.ContainsAny(first, "/ ") {
		t.Fatalf("id %q contains unsafe characters", first)
	}
	if first == second {
		t.Fatalf("ids collide: %q", first)
	}
}

func TestLiveTracksCurrentStep(t *testing.T) {
	live := runlog.NewLive()
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	live.Start(runlog.LiveRun{ID: "r1", Repo: "acme/widget", Issue: 42, Profile: "general", Started: start})
	live.Step("r1", "implement", "agent", start.Add(time.Second))
	snapshot := live.Snapshot()
	if len(snapshot) != 1 || snapshot[0].CurrentPath != "implement" || snapshot[0].Steps != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	live.Done("r1")
	if got := live.Snapshot(); len(got) != 0 {
		t.Fatalf("snapshot after done = %+v", got)
	}
}
