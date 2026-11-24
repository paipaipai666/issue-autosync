package workflow

import "testing"

func TestHasApprovalFindsANestedApproval(t *testing.T) {
	nodes := []Node{
		{ID: "implement", Type: NodeAgent},
		{ID: "fix", Type: NodeLoop, Max: 3, Until: UntilGatePassed, OnExhausted: &Exhausted{Then: ExhaustPause, Question: "q"}, Nodes: []Node{
			{ID: "confirm", Type: NodeApproval, Question: "land it?"},
		}},
	}
	if !HasApproval(nodes) {
		t.Fatal("HasApproval() missed an approval nested inside a loop")
	}
}

func TestHasApprovalRejectsAWorkflowWithoutOne(t *testing.T) {
	nodes := []Node{
		{ID: "implement", Type: NodeAgent},
		{ID: "gate", Type: NodeRun, Run: []string{"go test ./..."}, Evidence: true},
	}
	if HasApproval(nodes) {
		t.Fatal("HasApproval() reported an approval that is not there")
	}
}
