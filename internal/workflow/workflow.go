package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type NodeType string

const (
	NodeAgent    NodeType = "agent"
	NodeRun      NodeType = "run"
	NodeApproval NodeType = "approval"
	NodeLoop     NodeType = "loop"
)

type Guard string

const (
	GuardAlways      Guard = "always"
	GuardTreeChanged Guard = "tree_changed"
	GuardGateFailed  Guard = "gate_failed"
	GuardLastFailed  Guard = "last_failed"
	GuardAttemptGT1  Guard = "attempt_gt_1"
)

type FailureMode string

const (
	FailureStop     FailureMode = "stop"
	FailureContinue FailureMode = "continue"
)

type Until string

const (
	UntilGatePassed Until = "gate_passed"
	UntilLastPassed Until = "last_passed"
)

type ExhaustAction string

const (
	ExhaustProceed ExhaustAction = "proceed"
	ExhaustPause   ExhaustAction = "pause"
	ExhaustRetry   ExhaustAction = "retry"
	ExhaustFail    ExhaustAction = "fail"
)

type Outcome string

const (
	OutcomeDraftPR Outcome = "draft_pr"
	OutcomeReport  Outcome = "report"
	OutcomeNone    Outcome = "none"
)

const (
	SessionNew      = "new"
	SessionResume   = "resume"
	SessionPrevious = "previous"

	MaxLoopIterations = 10
	MaxNodeBudget     = 200
	MaxLoopDepth      = 2
)

type Preset string

const (
	PresetInitial     Preset = "initial"
	PresetReview      Preset = "review"
	PresetTaskLog     Preset = "task_log"
	PresetVerifyFix   Preset = "verify_fix"
	PresetCIRepair    Preset = "ci_repair"
	PresetApplyReview Preset = "apply_review"
)

type TimeoutAction struct {
	After string        `json:"after,omitempty"`
	Then  ExhaustAction `json:"then,omitempty"`
}

type Exhausted struct {
	Run      []string      `json:"run,omitempty"`
	Then     ExhaustAction `json:"then,omitempty"`
	Question string        `json:"question,omitempty"`
}

type Node struct {
	ID          string         `json:"id"`
	Type        NodeType       `json:"type"`
	When        Guard          `json:"when,omitempty"`
	OnFailure   FailureMode    `json:"on_failure,omitempty"`
	Session     string         `json:"session,omitempty"`
	Preset      Preset         `json:"preset,omitempty"`
	Focus       string         `json:"focus,omitempty"`
	Prompt      string         `json:"prompt,omitempty"`
	Run         []string       `json:"run,omitempty"`
	Evidence    bool           `json:"evidence,omitempty"`
	Question    string         `json:"question,omitempty"`
	OnTimeout   *TimeoutAction `json:"on_timeout,omitempty"`
	Max         int            `json:"max,omitempty"`
	Until       Until          `json:"until,omitempty"`
	OnExhausted *Exhausted     `json:"on_exhausted,omitempty"`
	Nodes       []Node         `json:"nodes,omitempty"`
}

func Decode(raw json.RawMessage) ([]Node, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var nodes []Node
	if err := decoder.Decode(&nodes); err != nil {
		return nil, fmt.Errorf("workflow nodes: %w", err)
	}
	if decoder.More() {
		return nil, fmt.Errorf("workflow nodes: trailing JSON after the node list")
	}
	return nodes, nil
}

func Validate(nodes []Node, outcome Outcome, agent string) error {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	if len(nodes) == 0 {
		return fmt.Errorf("workflow has no nodes")
	}
	if outcome != OutcomeDraftPR && outcome != OutcomeReport && outcome != OutcomeNone {
		add("unknown outcome %q; use draft_pr, report, or none", outcome)
	}
	if outcome == OutcomeDraftPR && !HasEvidenceRun(nodes) {
		add("a draft_pr workflow needs at least one run node with evidence: true")
	}
	if budget := nodeBudget(nodes); budget > MaxNodeBudget {
		add("workflow exceeds the static node budget of %d (this one expands to %d)", MaxNodeBudget, budget)
	}

	ids := map[string]bool{}
	sessions := map[string]Node{}
	collect(nodes, 1, func(node Node, depth int, path string) {
		label := describe(node, path)
		if node.ID == "" {
			add("%s: id is required", path)
		} else if ids[node.ID] {
			add("duplicate node id %q", node.ID)
		} else {
			ids[node.ID] = true
		}
		if node.When != "" && !knownGuard(node.When) {
			add("%s: unknown when %q", label, node.When)
		}
		if node.OnFailure != "" && node.OnFailure != FailureStop && node.OnFailure != FailureContinue {
			add("%s: unknown on_failure %q", label, node.OnFailure)
		}
		validateNode(node, depth, label, agent, sessions, add)
		if node.Type == NodeAgent && node.ID != "" {
			sessions[node.ID] = node
		}
	})

	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

func validateNode(node Node, depth int, label, agent string, sessions map[string]Node, add func(string, ...any)) {
	switch node.Type {
	case NodeAgent:
		if len(node.Run) > 0 {
			add("%s: agent node cannot carry run commands", label)
		}
		if node.Preset != "" && !knownPreset(node.Preset) {
			add("%s: unknown preset %q", label, node.Preset)
		}
		if node.Preset != "" && strings.TrimSpace(node.Prompt) != "" {
			add("%s: cannot set both preset and prompt", label)
		}
		if node.Focus != "" {
			if node.Preset != PresetReview {
				add("%s: focus requires preset review", label)
			}
			if strings.TrimSpace(node.Prompt) != "" {
				add("%s: a focus node takes its prompt from the focus, not a custom prompt", label)
			}
			if !validFocusID(node.Focus) {
				add("%s: focus must be a lowercase slug of at most 32 characters", label)
			}
		}
		validateSession(node, label, agent, sessions, add)
	case NodeRun:
		if len(node.Run) == 0 {
			add("%s: run node needs at least one command", label)
		}
		if node.Evidence && len(node.Run) == 0 {
			add("%s: an evidence run needs at least one command", label)
		}
		if node.Session != "" {
			add("%s: only agent nodes carry a session", label)
		}
		if node.Prompt != "" {
			add("%s: run node cannot carry a prompt", label)
		}
		if node.Nodes != nil {
			add("%s: run node cannot contain nodes", label)
		}
	case NodeApproval:
		if strings.TrimSpace(node.Question) == "" {
			add("%s: approval node needs a question", label)
		}
		if node.OnTimeout != nil && node.OnTimeout.Then != "" &&
			node.OnTimeout.Then != ExhaustFail && node.OnTimeout.Then != ExhaustPause {
			add("%s: on_timeout.then must be fail or pause", label)
		}
		if node.OnTimeout != nil {
			add("%s: approval timeouts are not implemented yet; leave on_timeout unset", label)
		}
		if node.Session != "" || len(node.Run) > 0 || node.Nodes != nil {
			add("%s: approval node carries only a question and an optional timeout", label)
		}
	case NodeLoop:
		validateLoop(node, depth, label, add)
	default:
		add("%s: unknown type %q; use agent, run, approval, or loop", label, node.Type)
	}
}

func validateLoop(node Node, depth int, label string, add func(string, ...any)) {
	if depth > MaxLoopDepth {
		add("%s: loop nested deeper than %d", label, MaxLoopDepth)
	}
	if node.Max == 0 {
		add("%s: max is required for a loop", label)
	} else if node.Max < 1 || node.Max > MaxLoopIterations {
		add("%s: max must be between 1 and %d", label, MaxLoopIterations)
	}
	if node.Until != UntilGatePassed && node.Until != UntilLastPassed {
		add("%s: unknown until %q; use gate_passed or last_passed", label, node.Until)
	} else if !untilProduced(node, node.Until) {
		add("%s: until %q, but no node in the body produces it", label, node.Until)
	}
	if node.OnExhausted == nil {
		add("%s: on_exhausted is required; a loop that runs out of attempts must say what happens", label)
	} else {
		validateExhausted(node.OnExhausted, label, add)
	}
	if len(node.Nodes) == 0 {
		add("%s: loop body is empty", label)
	}
	if node.Session != "" || node.Prompt != "" || len(node.Run) > 0 {
		add("%s: loop node carries only max, until, on_exhausted, and nodes", label)
	}
}

func validateExhausted(exhausted *Exhausted, label string, add func(string, ...any)) {
	switch exhausted.Then {
	case ExhaustProceed, ExhaustPause, ExhaustFail, ExhaustRetry:
	case "":
		add("%s: on_exhausted.then is required", label)
	default:
		add("%s: unknown on_exhausted.then %q; use proceed, pause, retry, or fail", label, exhausted.Then)
	}
	if (exhausted.Then == ExhaustPause || exhausted.Then == ExhaustRetry) && strings.TrimSpace(exhausted.Question) == "" {
		add("%s: on_exhausted.then %q needs a question for the maintainer", label, exhausted.Then)
	}
	for _, command := range exhausted.Run {
		if touchesRemote(command) {
			add("%s: on_exhausted.run must not touch the remote: %q", label, command)
		}
	}
}

func validateSession(node Node, label, agent string, sessions map[string]Node, add func(string, ...any)) {
	session := node.Session
	if session == "" || session == SessionNew {
		return
	}
	if agent == "pi" {
		add("%s: pi keeps no session, so session must be new", label)
		return
	}
	if session == SessionResume || session == SessionPrevious {
		return
	}
	source, ok := sessions[session]
	if !ok {
		add("%s: session refers to %q, which is not an earlier agent node", label, session)
	}
	_ = source
}

func untilProduced(node Node, until Until) bool {
	if len(node.Nodes) == 0 {
		return false
	}
	switch until {
	case UntilGatePassed:
		return HasEvidenceRun(node.Nodes)
	case UntilLastPassed:
		return true
	}
	return false
}

// HasEvidenceRun reports whether any node in the tree records verification
// evidence. A workflow without one can reach its outcome without proving anything.
func HasEvidenceRun(nodes []Node) bool {
	for _, node := range nodes {
		if node.Type == NodeRun && node.Evidence && len(node.Run) > 0 {
			return true
		}
		if len(node.Nodes) > 0 && HasEvidenceRun(node.Nodes) {
			return true
		}
	}
	return false
}

func nodeBudget(nodes []Node) int {
	total := 0
	for _, node := range nodes {
		if node.Type == NodeLoop {
			inner := nodeBudget(node.Nodes)
			if inner == 0 {
				inner = 1
			}
			iterations := node.Max
			if iterations < 1 {
				iterations = 1
			}
			total += 1 + iterations*inner
			continue
		}
		total++
	}
	return total
}

func validFocusID(focus string) bool {
	if len(focus) == 0 || len(focus) > 32 {
		return false
	}
	for index, char := range focus {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= '0' && char <= '9' && index > 0:
		case char == '-' && index > 0:
		default:
			return false
		}
	}
	return true
}

func knownGuard(guard Guard) bool {
	switch guard {
	case GuardAlways, GuardTreeChanged, GuardGateFailed, GuardLastFailed, GuardAttemptGT1:
		return true
	}
	return false
}

func knownPreset(preset Preset) bool {
	switch preset {
	case PresetInitial, PresetReview, PresetTaskLog, PresetVerifyFix, PresetCIRepair, PresetApplyReview:
		return true
	}
	return false
}

func touchesRemote(command string) bool {
	fields := strings.Fields(command)
	for i := 0; i < len(fields); i++ {
		word := fields[i]
		if word == "push" && i > 0 && strings.HasSuffix(fields[i-1], "git") {
			return true
		}
		if strings.HasPrefix(word, "gh") && i+1 < len(fields) && (fields[i+1] == "pr" || fields[i+1] == "issue") {
			return true
		}
	}
	return false
}

func collect(nodes []Node, depth int, visit func(Node, int, string)) {
	walk(nodes, depth, "nodes", visit)
}

func walk(nodes []Node, depth int, path string, visit func(Node, int, string)) {
	for index, node := range nodes {
		where := fmt.Sprintf("%s[%d]", path, index)
		visit(node, depth, where)
		if len(node.Nodes) > 0 {
			walk(node.Nodes, depth+1, where+".nodes", visit)
		}
	}
}

func describe(node Node, path string) string {
	if node.ID != "" {
		return fmt.Sprintf("node %q", node.ID)
	}
	return path
}
