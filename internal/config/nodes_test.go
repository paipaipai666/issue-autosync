package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "issue-autosync.jsonc")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

const nodeWorkflowConfig = `{
  "repos": [{"repo": "acme/backend", "routes": [{"label": "ready", "profile": "custom"}]}],
  "profiles": {
    "custom": {
      "outcome": "draft_pr",
      "nodes": [
        {"id": "work", "type": "agent"},
        {"id": "check", "type": "run", "run": ["go test ./..."], "evidence": true}
      ]
    }
  }
}`

func TestProfileNodesAreDecoded(t *testing.T) {
	cfg, err := LoadFile(writeConfig(t, nodeWorkflowConfig), os.Getenv)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	profile, ok := cfg.Profiles["custom"]
	if !ok {
		t.Fatal("profile custom missing")
	}
	if len(profile.Nodes) != 2 || profile.Nodes[0].ID != "work" || profile.Nodes[1].ID != "check" {
		t.Fatalf("nodes = %+v, want the two declared nodes", profile.Nodes)
	}
	if profile.Outcome != "draft_pr" {
		t.Fatalf("outcome = %q, want draft_pr", profile.Outcome)
	}
}

func TestProfileNodesDefaultToDraftPR(t *testing.T) {
	body := strings.Replace(nodeWorkflowConfig, `"outcome": "draft_pr",`, "", 1)
	cfg, err := LoadFile(writeConfig(t, body), os.Getenv)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if got := cfg.Profiles["custom"].Outcome; got != "draft_pr" {
		t.Fatalf("outcome = %q, want the draft_pr default", got)
	}
}

func TestProfileRejectsInvalidWorkflow(t *testing.T) {
	body := strings.Replace(nodeWorkflowConfig, `"type": "run"`, `"type": "script"`, 1)
	_, err := LoadFile(writeConfig(t, body), os.Getenv)
	if err == nil {
		t.Fatal("want an error for an unknown node type")
	}
	if !strings.Contains(err.Error(), `node "check": unknown type "script"`) {
		t.Fatalf("error = %v, want the unknown node type", err)
	}
}

func TestProfileRejectsNodesAndInstructionsTogether(t *testing.T) {
	body := strings.Replace(nodeWorkflowConfig, `"outcome": "draft_pr",`, `"outcome": "draft_pr", "instructions": ["do the thing"],`, 1)
	_, err := LoadFile(writeConfig(t, body), os.Getenv)
	if err == nil {
		t.Fatal("want an error when nodes and instructions are both set")
	}
	if !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("error = %v, want the combination error", err)
	}
}

func TestProfileRejectsStatefulSessionsForPi(t *testing.T) {
	body := `{
  "agent": "pi",
  "repos": [{"repo": "acme/backend", "routes": [{"label": "ready", "profile": "custom"}]}],
  "profiles": {
    "custom": {
      "nodes": [
        {"id": "work", "type": "agent", "session": "resume"},
        {"id": "check", "type": "run", "run": ["go test ./..."], "evidence": true}
      ]
    }
  }
}`
	_, err := LoadFile(writeConfig(t, body), os.Getenv)
	if err == nil {
		t.Fatal("want an error for a stateful session under pi")
	}
	if !strings.Contains(err.Error(), "pi") {
		t.Fatalf("error = %v, want a note about pi", err)
	}
}

func TestExampleConfigStillLoads(t *testing.T) {
	path := filepath.Join("..", "..", "configs", "issue-autosync.example.jsonc")
	cfg, err := LoadFile(path, os.Getenv)
	if err != nil {
		t.Fatalf("load the shipped example config: %v", err)
	}
	profile, ok := cfg.Profiles["reviewed-go"]
	if !ok {
		t.Fatal("the example config lost its reviewed-go profile")
	}
	if len(profile.Nodes) != 5 {
		t.Fatalf("reviewed-go nodes = %d, want 5", len(profile.Nodes))
	}
	if profile.Nodes[1].Type != "loop" || profile.Nodes[1].OnExhausted == nil {
		t.Fatalf("reviewed-go second node = %+v, want the repair loop", profile.Nodes[1])
	}
	if profile.Nodes[4].Type != "approval" {
		t.Fatalf("reviewed-go last node = %+v, want the approval", profile.Nodes[4])
	}
}
