// Package effective expands a profile into the workflow the worker actually runs.
package effective

import (
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

// Outcome resolves how a finished profile lands.
func Outcome(profile config.ProfileConfig) workflow.Outcome {
	if profile.Outcome != "" {
		return profile.Outcome
	}
	if profile.Mode == config.ProfileModeInvestigate {
		return workflow.OutcomeReport
	}
	return workflow.OutcomeDraftPR
}

// Nodes returns the node list for a profile: its declared nodes, or the
// built-in pipeline when it declares none.
func Nodes(profile config.ProfileConfig) []workflow.Node {
	if len(profile.Nodes) > 0 {
		return profile.Nodes
	}
	if profile.Mode == config.ProfileModeInvestigate {
		return []workflow.Node{{ID: "investigate", Type: workflow.NodeAgent, Preset: workflow.PresetInitial}}
	}

	nodes := []workflow.Node{{ID: "implement", Type: workflow.NodeAgent, Preset: workflow.PresetInitial, Session: workflow.SessionResume}}
	if len(profile.VerifyCommands) > 0 {
		nodes = append(nodes, workflow.Node{
			ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
			Nodes: []workflow.Node{
				{ID: "fix", Type: workflow.NodeAgent, Preset: workflow.PresetVerifyFix, Session: workflow.SessionPrevious, When: workflow.GuardGateFailed},
				{ID: "gate", Type: workflow.NodeRun, Run: profile.VerifyCommands, Evidence: true, OnFailure: workflow.FailureContinue},
			},
		})
	}
	if profile.ShouldRunReview() {
		nodes = append(nodes, reviewNodes(profile)...)
	}
	if profile.ShouldRunTaskLog() {
		nodes = append(nodes, workflow.Node{ID: "tasklog", Type: workflow.NodeAgent, Preset: workflow.PresetTaskLog, Session: workflow.SessionPrevious})
	}
	return nodes
}

func reviewNodes(profile config.ProfileConfig) []workflow.Node {
	nodes := make([]workflow.Node, 0, len(prompt.FocusNames())+2)
	for _, focus := range prompt.FocusNames() {
		nodes = append(nodes, workflow.Node{
			ID:     "review-" + focus,
			Type:   workflow.NodeAgent,
			Preset: workflow.PresetReview,
			Focus:  focus,
		})
	}
	nodes = append(nodes, workflow.Node{
		ID:      "apply-review",
		Type:    workflow.NodeAgent,
		Preset:  workflow.PresetApplyReview,
		Session: workflow.SessionResume,
	})
	if len(profile.VerifyCommands) > 0 {
		nodes = append(nodes, workflow.Node{
			ID: "regate", Type: workflow.NodeRun, Run: profile.VerifyCommands,
			Evidence: true, When: workflow.GuardTreeChanged,
		})
	}
	return nodes
}
