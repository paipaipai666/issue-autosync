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

func TestUsageReadsLastReportedTotals(t *testing.T) {
	output := `{"type":"turn","usage":{"input":50,"output":10,"totalTokens":60}}
{"type":"turn","usage":{"input":50,"output":10,"totalTokens":60}}`
	usage, ok := (&Runner{}).Usage(output)
	if !ok || usage.Total != 60 {
		t.Fatalf("Usage() = %+v, ok = %v; want the last cumulative total", usage, ok)
	}
}

func TestUsageReadsNestedMessageUsage(t *testing.T) {
	output := `{"type":"message","message":{"usage":{"input":5,"output":1,"totalTokens":6,"cost":{"total":0.0001}}}}`
	usage, ok := (&Runner{}).Usage(output)
	if !ok || usage.Total != 6 || usage.CostUSD != 0.0001 {
		t.Fatalf("Usage() = %+v, ok = %v", usage, ok)
	}
}

func TestUsageAbsent(t *testing.T) {
	if _, ok := (&Runner{}).Usage(`{"type":"status"}`); ok {
		t.Fatal("Usage() invented usage for a stream without usage")
	}
}

func TestUsageReadsDSHStepEndShape(t *testing.T) {
	line := `{"type":"status","phase":"step_end","turn":1,"step":58,"usage":{"inputTokens":487,"outputTokens":195,"totalTokens":74282,"cacheReadTokens":73600}}`
	usage, ok := (&Runner{}).Usage(line)
	if !ok {
		t.Fatal("Usage() reported no usage for a real dsh step_end event")
	}
	if usage.Input != 487 || usage.Output != 195 || usage.Total != 74282 || usage.CacheRead != 73600 {
		t.Fatalf("Usage() = %+v", usage)
	}
}
