package workflow

import (
	"strings"
	"testing"
)

func focusWorkflow(focus string, preset Preset) []Node {
	return []Node{
		{ID: "gate", Type: NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		{ID: "review-runtime", Type: NodeAgent, Preset: preset, Focus: focus},
	}
}

func TestFocusRequiresTheReviewPreset(t *testing.T) {
	err := Validate(focusWorkflow("runtime", PresetInitial), OutcomeDraftPR, "dsh")
	if err == nil || !strings.Contains(err.Error(), "focus requires preset review") {
		t.Fatalf("want a focus/preset complaint, got %v", err)
	}
}

func TestFocusRejectsAnUnknownShape(t *testing.T) {
	for _, focus := range []string{"Runtime", "run_time", "-runtime", "runtime focus", strings.Repeat("a", 40)} {
		err := Validate(focusWorkflow(focus, PresetReview), OutcomeDraftPR, "dsh")
		if err == nil || !strings.Contains(err.Error(), "focus must be a lowercase slug") {
			t.Fatalf("focus %q: want a slug complaint, got %v", focus, err)
		}
	}
}

func TestFocusCannotCarryACustomPrompt(t *testing.T) {
	nodes := focusWorkflow("runtime", PresetReview)
	nodes[1].Prompt = "look at everything"
	err := Validate(nodes, OutcomeDraftPR, "dsh")
	if err == nil || !strings.Contains(err.Error(), "focus node takes its prompt from the focus") {
		t.Fatalf("want a prompt/focus complaint, got %v", err)
	}
}

func TestFocusIsAcceptedOnAReviewNode(t *testing.T) {
	if err := Validate(focusWorkflow("runtime", PresetReview), OutcomeDraftPR, "dsh"); err != nil {
		t.Fatalf("a narrow review node must be valid: %v", err)
	}
}
