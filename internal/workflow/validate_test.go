package workflow_test

import (
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func gate(id string) workflow.Node {
	return workflow.Node{ID: id, Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true}
}

func agent(id string) workflow.Node {
	return workflow.Node{ID: id, Type: workflow.NodeAgent, Prompt: "do the task"}
}

func TestValidateAcceptsALegalLandingWorkflow(t *testing.T) {
	nodes := []workflow.Node{
		agent("implement"),
		gate("gate"),
		{ID: "review", Type: workflow.NodeAgent, Session: "previous", Prompt: "review"},
		{ID: "confirm", Type: workflow.NodeApproval, Question: "ship it?"},
	}
	if err := workflow.Validate(nodes, workflow.OutcomeDraftPR, "dsh"); err != nil {
		t.Fatalf("legal workflow rejected: %v", err)
	}
}

func TestValidateRejections(t *testing.T) {
	loop := func(body ...workflow.Node) workflow.Node {
		return workflow.Node{
			ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustPause, Question: "keep going?"},
			Nodes:       body,
		}
	}

	cases := []struct {
		name    string
		nodes   []workflow.Node
		outcome workflow.Outcome
		agent   string
		want    string
	}{
		{
			name:    "no nodes",
			nodes:   nil,
			outcome: workflow.OutcomeDraftPR,
			want:    "workflow has no nodes",
		},
		{
			name:    "landing without an evidence run",
			nodes:   []workflow.Node{agent("implement")},
			outcome: workflow.OutcomeDraftPR,
			want:    "needs at least one run node with evidence",
		},
		{
			name:    "report outcome needs no gate",
			nodes:   []workflow.Node{agent("investigate")},
			outcome: workflow.OutcomeReport,
			want:    "",
		},
		{
			name:    "duplicate node id",
			nodes:   []workflow.Node{agent("implement"), gate("implement")},
			outcome: workflow.OutcomeDraftPR,
			want:    `duplicate node id "implement"`,
		},
		{
			name:    "unknown node type",
			nodes:   []workflow.Node{{ID: "x", Type: "script"}},
			outcome: workflow.OutcomeReport,
			want:    "unknown type",
		},
		{
			name:    "run node without commands",
			nodes:   []workflow.Node{{ID: "gate", Type: workflow.NodeRun, Evidence: true}},
			outcome: workflow.OutcomeReport,
			want:    "run node needs at least one command",
		},
		{
			name:    "session on a run node",
			nodes:   []workflow.Node{{ID: "gate", Type: workflow.NodeRun, Run: []string{"true"}, Session: "previous"}},
			outcome: workflow.OutcomeReport,
			want:    "only agent nodes carry a session",
		},
		{
			name:    "session names a later node",
			nodes:   []workflow.Node{{ID: "review", Type: workflow.NodeAgent, Session: "implement"}, agent("implement")},
			outcome: workflow.OutcomeReport,
			want:    `session refers to "implement", which is not an earlier agent node`,
		},
		{
			name:    "session names a run node",
			nodes:   []workflow.Node{{ID: "gate", Type: workflow.NodeRun, Run: []string{"true"}}, {ID: "review", Type: workflow.NodeAgent, Session: "gate"}},
			outcome: workflow.OutcomeReport,
			want:    `not an earlier agent node`,
		},
		{
			name:    "approval timeouts are refused until they are enforced",
			nodes:   []workflow.Node{{ID: "a", Type: workflow.NodeApproval, Question: "ok?", OnTimeout: &workflow.TimeoutAction{After: "72h", Then: workflow.ExhaustFail}}},
			outcome: workflow.OutcomeReport,
			want:    "approval timeouts are not implemented",
		},
		{
			name:    "pi cannot resume",
			nodes:   []workflow.Node{{ID: "a", Type: workflow.NodeAgent}, {ID: "b", Type: workflow.NodeAgent, Session: "a"}},
			outcome: workflow.OutcomeReport,
			agent:   "pi",
			want:    "pi keeps no session",
		},
		{
			name:    "loop without max",
			nodes:   []workflow.Node{{ID: "repair", Type: workflow.NodeLoop, Until: workflow.UntilGatePassed, OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail}}},
			outcome: workflow.OutcomeReport,
			want:    "max is required",
		},
		{
			name:    "loop with max above the limit",
			nodes:   []workflow.Node{{ID: "repair", Type: workflow.NodeLoop, Max: 11, Until: workflow.UntilGatePassed, OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail}}},
			outcome: workflow.OutcomeReport,
			want:    "max must be between 1 and 10",
		},
		{
			name:    "loop without on_exhausted",
			nodes:   []workflow.Node{{ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed, Nodes: []workflow.Node{gate("gate")}}},
			outcome: workflow.OutcomeReport,
			want:    "on_exhausted is required",
		},
		{
			name:    "loop without a node that produces the until predicate",
			nodes:   []workflow.Node{loop(agent("fix"))},
			outcome: workflow.OutcomeReport,
			want:    "no node in the body produces it",
		},
		{
			name:    "retry without a question",
			nodes:   []workflow.Node{{ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed, OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustRetry}, Nodes: []workflow.Node{gate("gate")}}},
			outcome: workflow.OutcomeReport,
			want:    "needs a question for the maintainer",
		},
		{
			name: "rollback that pushes",
			nodes: []workflow.Node{{ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
				OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail, Run: []string{"git push origin HEAD"}},
				Nodes:       []workflow.Node{gate("gate")}}},
			outcome: workflow.OutcomeReport,
			want:    "must not touch the remote",
		},
		{
			name: "loop nested three deep",
			nodes: []workflow.Node{{ID: "l1", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
				OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
				Nodes: []workflow.Node{{ID: "l2", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
					OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
					Nodes: []workflow.Node{{ID: "l3", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
						OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
						Nodes:       []workflow.Node{gate("gate")}}}}}}},
			outcome: workflow.OutcomeReport,
			want:    "nested deeper than 2",
		},
		{
			name:    "unknown guard",
			nodes:   []workflow.Node{{ID: "a", Type: workflow.NodeAgent, When: "maybe"}},
			outcome: workflow.OutcomeReport,
			want:    "unknown when",
		},
		{
			name:    "preset and prompt together",
			nodes:   []workflow.Node{{ID: "a", Type: workflow.NodeAgent, Preset: workflow.PresetReview, Prompt: "review this"}},
			outcome: workflow.OutcomeReport,
			want:    "cannot set both preset and prompt",
		},
		{
			name:    "unknown preset",
			nodes:   []workflow.Node{{ID: "a", Type: workflow.NodeAgent, Preset: "vibes"}},
			outcome: workflow.OutcomeReport,
			want:    "unknown preset",
		},
		{
			name:    "unknown outcome",
			nodes:   []workflow.Node{agent("a")},
			outcome: "merge",
			want:    "unknown outcome",
		},
		{
			name:    "budget over the static limit",
			nodes:   bigWorkflow(220),
			outcome: workflow.OutcomeDraftPR,
			want:    "exceeds the static node budget",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workflow.Validate(tc.nodes, tc.outcome, tc.agent)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected an error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func bigWorkflow(count int) []workflow.Node {
	nodes := make([]workflow.Node, 0, count)
	for i := 0; i < count; i++ {
		nodes = append(nodes, workflow.Node{ID: "n" + itoa(i), Type: workflow.NodeRun, Run: []string{"true"}, Evidence: true})
	}
	return nodes
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}
