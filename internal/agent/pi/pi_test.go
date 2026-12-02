package pi

import (
	"reflect"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestArgs(t *testing.T) {
	runner := New(config.Config{PiArgs: []string{"--model", "test-model"}})
	got := runner.args("do the work")
	want := []string{"--print", "--no-session", "--approve", "--mode", "json", "--model", "test-model", "do the work"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args() = %#v, want %#v", got, want)
	}
}

func TestSessionID(t *testing.T) {
	output := `{"type":"session","version":3,"id":"0193f0c2-3d5f-7a10-9d57-8f4f5b2c1a00","timestamp":"2024-12-03T14:00:00.000Z","cwd":"/repo"}
{"type":"message","role":"assistant","content":"ok"}`
	if got := (&Runner{}).SessionID(output); got != "0193f0c2-3d5f-7a10-9d57-8f4f5b2c1a00" {
		t.Fatalf("SessionID() = %q", got)
	}
	if got := (&Runner{}).SessionID(`{"type":"session","version":3}`); got != "" {
		t.Fatalf("SessionID() = %q, want empty", got)
	}
}

func TestUsageSumsAssistantMessages(t *testing.T) {
	output := `{"type":"message_start","message":{"role":"assistant"}}
{"type":"message_update","usage":{"input":100,"output":1,"cacheRead":0,"cacheWrite":0,"totalTokens":101,"cost":{"total":0}},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Hello "}}
{"type":"message_end","message":{"role":"assistant","usage":{"input":120,"output":30,"cacheRead":10,"cacheWrite":5,"totalTokens":165,"cost":{"total":0.0042}}}}
{"type":"message_end","message":{"role":"assistant","usage":{"input":80,"output":20,"totalTokens":100,"cost":{"total":0.001}}}}`
	usage, ok := (&Runner{}).Usage(output)
	if !ok {
		t.Fatal("Usage() reported no usage for a JSONL stream with message_end usage")
	}
	want := struct {
		input, output, cacheRead, cacheWrite, total int
		cost                                        float64
	}{200, 50, 10, 5, 265, 0.0052}
	got := struct {
		input, output, cacheRead, cacheWrite, total int
		cost                                        float64
	}{usage.Input, usage.Output, usage.CacheRead, usage.CacheWrite, usage.Total, usage.CostUSD}
	if got != want {
		t.Fatalf("Usage() = %+v, want %+v", got, want)
	}
}

func TestUsageFallsBackToLastStreamUpdate(t *testing.T) {
	output := `{"type":"message_update","usage":{"input":100,"output":1,"totalTokens":101}}`
	usage, ok := (&Runner{}).Usage(output)
	if !ok || usage.Total != 101 {
		t.Fatalf("Usage() = %+v, ok = %v", usage, ok)
	}
}

func TestUsageAbsent(t *testing.T) {
	if _, ok := (&Runner{}).Usage("just text"); ok {
		t.Fatal("Usage() invented usage for plain text")
	}
}
