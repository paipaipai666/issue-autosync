package workflow

import (
	"context"
	"errors"
	"fmt"
)

type Evidence struct {
	Command  string
	ExitCode int
	Output   string
}

type NodeOutcome struct {
	Session  string
	ExitCode int
	Evidence []Evidence
	Paused   bool
}

type Runtime interface {
	Agent(ctx context.Context, node Node, path string, session string, attempt int) (NodeOutcome, error)
	Commands(ctx context.Context, node Node, path string, attempt int) (NodeOutcome, error)
	Ask(ctx context.Context, node Node, path string) (bool, error)
	Digest() string
}

type Result struct {
	Evidence []Evidence
	Paused   bool
	Pending  string
}

var (
	ErrExhausted = errors.New("workflow loop exhausted")
	errPaused    = errors.New("workflow paused for a human")
)

type Executor struct {
	nodes         []Node
	runtime       Runtime
	ResumeSession string
	OnNode        func(nodeID string)
	OnNodeDone    func(nodeID string)
	OnIteration   func(nodeID string, iteration int)

	state *execState
}

type execState struct {
	evidence       []Evidence
	sessions       map[string]string
	lastSession    string
	lastGateDigest string
	gateFailed     bool
	lastFailed     bool
	iteration      int
	pending        string
	paused         bool
}

func NewExecutor(nodes []Node, runtime Runtime) *Executor {
	return &Executor{nodes: nodes, runtime: runtime}
}

func (e *Executor) Run(ctx context.Context) (Result, error) {
	e.state = &execState{sessions: map[string]string{}}
	err := e.runNodes(ctx, e.nodes, "")
	result := Result{Evidence: e.state.evidence, Paused: e.state.paused, Pending: e.state.pending}
	if errors.Is(err, errPaused) {
		return result, nil
	}
	return result, err
}

func (e *Executor) runNodes(ctx context.Context, nodes []Node, parent string) error {
	for _, node := range nodes {
		path := joinPath(parent, node.ID)
		if e.state.iteration > 0 && e.OnIteration != nil {
			e.OnIteration(node.ID, e.state.iteration)
		}
		if !e.allows(node.When) {
			continue
		}
		if e.OnNode != nil {
			e.OnNode(node.ID)
		}
		if node.Type == NodeLoop {
			if err := e.runLoop(ctx, node, path); err != nil {
				return err
			}
			continue
		}
		if err := e.runNode(ctx, node, path); err != nil {
			return err
		}
		if e.OnNodeDone != nil {
			e.OnNodeDone(node.ID)
		}
	}
	return nil
}

func (e *Executor) runNode(ctx context.Context, node Node, path string) error {
	switch node.Type {
	case NodeAgent:
		return e.runAgent(ctx, node, path)
	case NodeRun:
		return e.runCommands(ctx, node, path)
	case NodeApproval:
		paused, err := e.runtime.Ask(ctx, node, path)
		if err != nil {
			return err
		}
		if paused {
			return e.pause(path)
		}
		return nil
	default:
		return fmt.Errorf("node %q: unknown type %q", node.ID, node.Type)
	}
}

func (e *Executor) runAgent(ctx context.Context, node Node, path string) error {
	outcome, err := e.runtime.Agent(ctx, node, path, e.session(node.Session), e.state.iteration)
	if err != nil {
		return nodeFailure(node, path, err)
	}
	if outcome.Paused {
		return e.pause(path)
	}
	if outcome.Session != "" {
		e.state.sessions[node.ID] = outcome.Session
		e.state.lastSession = outcome.Session
	}
	if outcome.ExitCode != 0 {
		return nodeFailure(node, path, fmt.Errorf("agent exited with code %d", outcome.ExitCode))
	}
	e.state.lastFailed = false
	return nil
}

func (e *Executor) runCommands(ctx context.Context, node Node, path string) error {
	outcome, err := e.runtime.Commands(ctx, node, path, e.state.iteration)
	if err != nil {
		return nodeFailure(node, path, err)
	}
	if node.Evidence && outcome.ExitCode == 0 {
		e.state.evidence = append(e.state.evidence, outcome.Evidence...)
		e.state.lastGateDigest = e.runtime.Digest()
	}
	if outcome.ExitCode != 0 {
		e.state.lastFailed = true
		if node.Evidence {
			e.state.gateFailed = true
		}
		if node.OnFailure == FailureContinue {
			return nil
		}
		return nodeFailure(node, path, fmt.Errorf("command exited with code %d", outcome.ExitCode))
	}
	e.state.gateFailed = false
	e.state.lastFailed = false
	return nil
}

func (e *Executor) runLoop(ctx context.Context, node Node, path string) error {
	attempts := node.Max
	for pass := 0; pass < 2; pass++ {
		for iteration := 1; iteration <= attempts; iteration++ {
			e.state.iteration = iteration
			gatePassed := false
			failed := false
			body := &loopBody{gatePassed: &gatePassed, failed: &failed}
			if err := e.runLoopBody(ctx, node.Nodes, path, body); err != nil {
				e.state.iteration = 0
				return err
			}
			if satisfies(node.Until, gatePassed) {
				e.state.iteration = 0
				return nil
			}
		}
		e.state.iteration = 0
		paused, err := e.exhaust(ctx, node, path)
		if err != nil {
			return err
		}
		if paused {
			return errPaused
		}
		if node.OnExhausted == nil || node.OnExhausted.Then != ExhaustRetry {
			return nil
		}
		attempts = node.Max
	}
	return ErrExhausted
}

type loopBody struct {
	gatePassed *bool
	failed     *bool
}

func (e *Executor) runLoopBody(ctx context.Context, nodes []Node, path string, body *loopBody) error {
	for _, node := range nodes {
		child := joinPath(path, node.ID)
		if e.OnIteration != nil {
			e.OnIteration(node.ID, e.state.iteration)
		}
		if !e.allows(node.When) {
			continue
		}
		if e.OnNode != nil {
			e.OnNode(node.ID)
		}
		if node.Type == NodeLoop {
			if err := e.runLoop(ctx, node, child); err != nil {
				return err
			}
			continue
		}
		before := len(e.state.evidence)
		if err := e.runNode(ctx, node, child); err != nil {
			return err
		}
		if node.Type == NodeRun && node.Evidence && len(e.state.evidence) > before {
			*body.gatePassed = true
		}
	}
	return nil
}

func (e *Executor) exhaust(ctx context.Context, node Node, path string) (bool, error) {
	exhausted := node.OnExhausted
	if exhausted == nil {
		return false, fmt.Errorf("node %q: loop exhausted without a disposition", node.ID)
	}
	if len(exhausted.Run) > 0 {
		rollback := Node{ID: node.ID + "-rollback", Type: NodeRun, Run: exhausted.Run}
		if _, err := e.runtime.Commands(ctx, rollback, path+"[rollback]", e.state.iteration); err != nil {
			return false, err
		}
	}
	switch exhausted.Then {
	case ExhaustProceed:
		return false, nil
	case ExhaustFail:
		return false, fmt.Errorf("%w: node %q", ErrExhausted, node.ID)
	case ExhaustPause, ExhaustRetry:
		paused, err := e.runtime.Ask(ctx, Node{ID: path, Type: NodeApproval, Question: exhausted.Question}, path)
		if err != nil {
			return false, err
		}
		if !paused {
			return false, nil
		}
		e.state.paused = true
		e.state.pending = pendingFor(exhausted.Then, path)
		return true, nil
	default:
		return false, fmt.Errorf("node %q: unknown on_exhausted %q", node.ID, exhausted.Then)
	}
}

func (e *Executor) pause(path string) error {
	e.state.paused = true
	e.state.pending = path
	return errPaused
}

func (e *Executor) session(mode string) string {
	switch mode {
	case "", SessionNew:
		return ""
	case SessionResume:
		return e.ResumeSession
	case SessionPrevious:
		return e.state.lastSession
	default:
		return e.state.sessions[mode]
	}
}

func (e *Executor) allows(guard Guard) bool {
	switch guard {
	case "", GuardAlways:
		return true
	case GuardTreeChanged:
		return e.state.lastGateDigest != "" && e.runtime.Digest() != e.state.lastGateDigest
	case GuardGateFailed:
		return e.state.gateFailed
	case GuardLastFailed:
		return e.state.lastFailed
	case GuardAttemptGT1:
		return e.state.iteration > 1
	}
	return false
}

func satisfies(until Until, gatePassed bool) bool {
	switch until {
	case UntilGatePassed:
		return gatePassed
	case UntilLastPassed:
		return true
	}
	return false
}

func nodeFailure(node Node, path string, err error) error {
	return fmt.Errorf("node %q (%s): %w", node.ID, path, err)
}

func pendingFor(action ExhaustAction, path string) string {
	return path
}

func joinPath(parent, id string) string {
	if parent == "" {
		return id
	}
	return parent + "/" + id
}
