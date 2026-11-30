package workflow_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

type fakeRuntime struct {
	agentCalls   []string
	commandCalls []string
	askCalls     []string
	agentPaths   []string
	commandPaths []string
	askPaths     []string
	exitCodes    map[string]int
	agentSession string
	digest       string
	paused       bool
}

func (f *fakeRuntime) Agent(ctx context.Context, node workflow.Node, path string, session string, attempt int) (workflow.NodeOutcome, error) {
	f.agentCalls = append(f.agentCalls, node.ID)
	f.agentPaths = append(f.agentPaths, path)
	outcome := workflow.NodeOutcome{Session: f.agentSession, ExitCode: f.exitCodes[node.ID]}
	outcome.Session = session
	return outcome, nil
}

func (f *fakeRuntime) Commands(ctx context.Context, node workflow.Node, path string, attempt int) (workflow.NodeOutcome, error) {
	f.commandCalls = append(f.commandCalls, node.ID)
	f.commandPaths = append(f.commandPaths, path)
	outcome := workflow.NodeOutcome{ExitCode: f.exitCodes[node.ID]}
	if node.Evidence {
		outcome.Evidence = []workflow.Evidence{{Command: node.Run[0], ExitCode: outcome.ExitCode, Output: "output of " + node.ID}}
	}
	return outcome, nil
}

func (f *fakeRuntime) Ask(ctx context.Context, node workflow.Node, path string) (bool, error) {
	f.askCalls = append(f.askCalls, node.ID)
	f.askPaths = append(f.askPaths, path)
	return f.paused, nil
}

func (f *fakeRuntime) Digest() string { return f.digest }

func TestSequenceRunsEveryNodeInOrder(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "implement", Type: workflow.NodeAgent},
		{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		{ID: "review", Type: workflow.NodeAgent, Session: workflow.SessionPrevious},
	}
	result, err := workflow.NewExecutor(nodes, runtime).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Join(runtime.agentCalls, ",") != "implement,review" {
		t.Fatalf("agent calls = %v", runtime.agentCalls)
	}
	if strings.Join(runtime.commandCalls, ",") != "gate" {
		t.Fatalf("command calls = %v", runtime.commandCalls)
	}
	if len(result.Evidence) != 1 || result.Evidence[0].Command != "go test ./..." {
		t.Fatalf("evidence = %#v", result.Evidence)
	}
	if result.Paused {
		t.Fatal("workflow reported paused")
	}
}

func TestGuardSkipsANode(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		{ID: "fix", Type: workflow.NodeAgent, When: workflow.GuardGateFailed},
	}
	if _, err := workflow.NewExecutor(nodes, runtime).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(runtime.agentCalls) != 0 {
		t.Fatalf("fix ran even though the gate passed: %v", runtime.agentCalls)
	}
}

func TestLoopRetriesUntilTheGatePasses(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{"gate": 1}, digest: "d1"}
	gateCalls := 0
	nodes := []workflow.Node{
		{ID: "repair", Type: workflow.NodeLoop, Max: 3, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
			Nodes: []workflow.Node{
				{ID: "fix", Type: workflow.NodeAgent, When: workflow.GuardGateFailed},
				{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true, OnFailure: workflow.FailureContinue},
			}},
	}
	executor := workflow.NewExecutor(nodes, runtime)
	executor.OnIteration = func(nodeID string, iteration int) {
		if nodeID != "gate" {
			return
		}
		gateCalls++
		if gateCalls == 3 {
			runtime.exitCodes["gate"] = 0
		}
	}
	if _, err := executor.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gateCalls != 3 {
		t.Fatalf("gate ran %d times, want 3", gateCalls)
	}
	if strings.Join(runtime.agentCalls, ",") != "fix,fix" {
		t.Fatalf("fix ran %v times, want twice", runtime.agentCalls)
	}
}

func TestLoopExhaustionCanFail(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{"gate": 1}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustFail},
			Nodes: []workflow.Node{
				{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true, OnFailure: workflow.FailureContinue},
			}},
	}
	_, err := workflow.NewExecutor(nodes, runtime).Run(context.Background())
	if !errors.Is(err, workflow.ErrExhausted) {
		t.Fatalf("err = %v, want ErrExhausted", err)
	}
}

func TestLoopExhaustionCanPause(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{"gate": 1}, digest: "d1", paused: true}
	nodes := []workflow.Node{
		{ID: "repair", Type: workflow.NodeLoop, Max: 2, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustPause, Question: "keep going?"},
			Nodes: []workflow.Node{
				{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true, OnFailure: workflow.FailureContinue},
			}},
	}
	result, err := workflow.NewExecutor(nodes, runtime).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Paused {
		t.Fatal("workflow did not pause")
	}
	if result.Pending != "repair" {
		t.Fatalf("Pending = %q, want repair", result.Pending)
	}
}

func TestApprovalPausesTheWorkflow(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{}, digest: "d1", paused: true}
	nodes := []workflow.Node{
		{ID: "implement", Type: workflow.NodeAgent},
		{ID: "confirm", Type: workflow.NodeApproval, Question: "ship it?"},
	}
	result, err := workflow.NewExecutor(nodes, runtime).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Paused || result.Pending != "confirm" {
		t.Fatalf("result = %#v", result)
	}
	if len(runtime.askCalls) != 1 {
		t.Fatalf("ask calls = %v", runtime.askCalls)
	}
}

func TestTreeChangedGuardComparesDigests(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		{ID: "regate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true, When: workflow.GuardTreeChanged},
	}
	if _, err := workflow.NewExecutor(nodes, runtime).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(runtime.commandCalls) != 1 {
		t.Fatalf("regate ran without a tree change: %v", runtime.commandCalls)
	}

	runtime = &fakeRuntime{exitCodes: map[string]int{}, digest: "d1"}
	executor := workflow.NewExecutor(nodes, runtime)
	executor.OnNodeDone = func(nodeID string) {
		if nodeID == "gate" {
			runtime.digest = "d2"
		}
	}
	if _, err := executor.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(runtime.commandCalls) != 2 {
		t.Fatalf("regate did not run after a tree change: %v", runtime.commandCalls)
	}
}

func TestFailureStopsTheWorkflow(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{"gate": 1}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true},
		{ID: "after", Type: workflow.NodeAgent},
	}
	_, err := workflow.NewExecutor(nodes, runtime).Run(context.Background())
	if err == nil {
		t.Fatal("expected a failure")
	}
	if len(runtime.agentCalls) != 0 {
		t.Fatalf("workflow continued after a failure: %v", runtime.agentCalls)
	}
}

func TestRuntimeReceivesNodePath(t *testing.T) {
	runtime := &fakeRuntime{exitCodes: map[string]int{}, digest: "d1"}
	nodes := []workflow.Node{
		{ID: "implement", Type: workflow.NodeAgent},
		{ID: "repair", Type: workflow.NodeLoop, Max: 1, Until: workflow.UntilGatePassed,
			OnExhausted: &workflow.Exhausted{Then: workflow.ExhaustProceed},
			Nodes: []workflow.Node{
				{ID: "gate", Type: workflow.NodeRun, Run: []string{"go test ./..."}, Evidence: true, OnFailure: workflow.FailureContinue},
			}},
		{ID: "confirm", Type: workflow.NodeApproval, Question: "ok?"},
	}
	if _, err := workflow.NewExecutor(nodes, runtime).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Join(runtime.agentPaths, ",") != "implement" {
		t.Fatalf("agent paths = %v", runtime.agentPaths)
	}
	if strings.Join(runtime.commandPaths, ",") != "repair/gate" {
		t.Fatalf("command paths = %v", runtime.commandPaths)
	}
	if strings.Join(runtime.askPaths, ",") != "confirm" {
		t.Fatalf("approval paths = %v", runtime.askPaths)
	}
}
