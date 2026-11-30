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
