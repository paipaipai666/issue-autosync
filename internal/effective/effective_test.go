package effective_test

import (
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/effective"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func nodeIDs(nodes []workflow.Node) []string {
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	return ids
}

func has(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func TestNodesExpandsTheBuiltinPipeline(t *testing.T) {
	profile := config.ProfileConfig{
		Mode:           config.ProfileModeGeneral,
		VerifyCommands: []string{"go test ./..."},
	}
	nodes := effective.Nodes(profile)
	ids := nodeIDs(nodes)
	if !has(ids, "implement") || !has(ids, "repair") || !has(ids, "tasklog") {
		t.Fatalf("builtin pipeline = %v", ids)
	}
	for _, focus := range prompt.FocusNames() {
		if !has(ids, "review-"+focus) {
			t.Fatalf("missing review node for focus %q in %v", focus, ids)
		}
	}
	if !has(ids, "apply-review") || !has(ids, "regate") {
		t.Fatalf("review pipeline = %v", ids)
	}
	for _, node := range nodes {
		if node.ID != "repair" {
			continue
		}
		if node.Type != workflow.NodeLoop || node.Max != 2 || node.Until != workflow.UntilGatePassed || node.OnExhausted == nil {
			t.Fatalf("repair node = %+v", node)
		}
		children := nodeIDs(node.Nodes)
		if len(children) != 2 || children[0] != "fix" || children[1] != "gate" {
			t.Fatalf("repair children = %v", children)
		}
	}
}

func TestNodesSkipsTheRepairLoopWithoutVerifyCommands(t *testing.T) {
	nodes := effective.Nodes(config.ProfileConfig{Mode: config.ProfileModeGeneral})
	if has(nodeIDs(nodes), "repair") {
		t.Fatalf("repair loop present without a gate: %v", nodeIDs(nodes))
	}
}

func TestInvestigateIsOneAgentNode(t *testing.T) {
	nodes := effective.Nodes(config.ProfileConfig{Mode: config.ProfileModeInvestigate})
	if len(nodes) != 1 || nodes[0].Type != workflow.NodeAgent {
		t.Fatalf("investigate nodes = %+v", nodes)
	}
}

func TestOutcomeDefaults(t *testing.T) {
	if got := effective.Outcome(config.ProfileConfig{Mode: config.ProfileModeInvestigate}); got != workflow.OutcomeReport {
		t.Fatalf("investigate outcome = %q", got)
	}
	if got := effective.Outcome(config.ProfileConfig{Mode: config.ProfileModeGeneral}); got != workflow.OutcomeDraftPR {
		t.Fatalf("general outcome = %q", got)
	}
	if got := effective.Outcome(config.ProfileConfig{Mode: config.ProfileModeGeneral, Outcome: workflow.OutcomeNone}); got != workflow.OutcomeNone {
		t.Fatalf("explicit outcome = %q", got)
	}
}
