package dsh

import "testing"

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
