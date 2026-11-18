package dsh

import (
	"reflect"
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestSessionID(t *testing.T) {
	output := `{"type":"status","phase":"turn_start"}
{"type":"session","sessionId":"session-a7e4e66a-d4cb-4936-8e27-d83585e250db","cwd":"/repo"}
{"type":"final","text":"ok"}`
	if got := (&Runner{}).SessionID(output); got != "session-a7e4e66a-d4cb-4936-8e27-d83585e250db" {
		t.Fatalf("SessionID() = %q", got)
	}
	if got := (&Runner{}).SessionID(`{"type":"status"}`); got != "" {
		t.Fatalf("SessionID() = %q, want empty", got)
	}
}

func TestArgsExcludesGitDir(t *testing.T) {
	runner := New(config.Config{
		Workspace:  "/srv/repo",
		DSHProfile: "headless",
		DSHArgs:    []string{"--extra", "val"},
	})
	got := runner.args("do work", "sess-1")
	want := []string{
		"--profile", "headless",
		"--permission-mode", "workspace-write",
		"--approval-policy", "never",
		"--json",
		"--session-id", "sess-1",
		"--extra", "val",
		"do work",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args() = %#v, want %#v", got, want)
	}
	for _, arg := range got {
		if arg == "--add-dir" || strings.Contains(arg, ".git") {
			t.Fatalf("args unexpectedly grants .git access: %#v", got)
		}
	}
}
