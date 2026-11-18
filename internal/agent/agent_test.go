package agent

import (
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestNewSelectsRunner(t *testing.T) {
	tests := []struct {
		agent string
		name  string
	}{
		{agent: "dsh", name: "dsh"},
		{agent: "pi", name: "pi"},
	}
	for _, test := range tests {
		runner, err := New(config.Config{Agent: test.agent})
		if err != nil {
			t.Fatalf("New(%q) error = %v", test.agent, err)
		}
		if runner.Name() != test.name {
			t.Fatalf("New(%q).Name() = %q, want %q", test.agent, runner.Name(), test.name)
		}
	}
}

func TestNewForAgentOverridesDefault(t *testing.T) {
	runner, err := NewForAgent(config.Config{Agent: "dsh"}, "pi")
	if err != nil {
		t.Fatalf("NewForAgent() error = %v", err)
	}
	if runner.Name() != "pi" {
		t.Fatalf("Name() = %q, want pi", runner.Name())
	}
}

func TestNewRejectsUnknownAgent(t *testing.T) {
	if _, err := New(config.Config{Agent: "other"}); err == nil {
		t.Fatal("New() accepted an unknown agent")
	}
}
