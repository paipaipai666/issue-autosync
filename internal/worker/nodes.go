package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/agent"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/tasklog"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func profileOutcome(profile config.ProfileConfig) workflow.Outcome {
	if profile.Outcome != "" {
		return profile.Outcome
	}
	if profile.Mode == config.ProfileModeInvestigate {
		return workflow.OutcomeReport
	}
	return workflow.OutcomeDraftPR
}

func builtinNodes(profile config.ProfileConfig) []workflow.Node {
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
		nodes = append(nodes,
			workflow.Node{ID: "review", Type: workflow.NodeAgent, Preset: workflow.PresetReview},
			workflow.Node{ID: "regate", Type: workflow.NodeRun, Run: profile.VerifyCommands, Evidence: true, When: workflow.GuardTreeChanged},
		)
	}
	if profile.ShouldRunTaskLog() {
		nodes = append(nodes, workflow.Node{ID: "tasklog", Type: workflow.NodeAgent, Preset: workflow.PresetTaskLog, Session: workflow.SessionPrevious})
	}
	return nodes
}

type nodeRunner struct {
	worker         *Worker
	runner         agent.Runner
	target         config.RepoTarget
	ghClient       RepoGitHub
	issue          gh.Issue
	profileName    string
	profile        config.ProfileConfig
	opts           prompt.TaskPromptOptions
	wtDir          string
	agentEnv       []string
	decisionPath   string
	implTimeout    time.Duration
	reviewTimeout  time.Duration
	taskLogTimeout time.Duration
	progress       *progressTracker
	logger         *logging.Logger
	meta           *metadata.IssueMetadata
	answer         string
	taskReport     func() (tasklog.Report, error)
	lastFailure    string
	evidence       []prompt.VerificationRecord
}

func (runtime *nodeRunner) Digest() string { return runtime.worker.treeDigest(runtime.wtDir) }

func (runtime *nodeRunner) Agent(ctx context.Context, node workflow.Node, session string, attempt int) (workflow.NodeOutcome, error) {
	promptText, timeout, err := runtime.buildPrompt(node)
	if err != nil {
		return workflow.NodeOutcome{}, err
	}
	runtime.progress.Advance(ctx, nodeLabel(node))
	runtime.logger.Printf("running node %q (%s) for %s issue #%d", node.ID, runtime.runner.Name(), runtime.target.Repo, runtime.issue.Number)
	result, runErr := runtime.runner.Run(ctx, promptText, session, execx.Options{
		Dir:     runtime.wtDir,
		Env:     runtime.agentEnv,
		Timeout: timeout,
		Stream:  runtime.logger.Writer(),
	})
	logAgentTails(node.ID, result, runtime.logger)
	if runErr != nil {
		return workflow.NodeOutcome{}, runErr
	}
	detected := runtime.runner.SessionID(result.Stdout)
	if detected != "" && detected != runtime.meta.Nodes[node.ID] {
		if err := runtime.saveSession(ctx, node.ID, detected); err != nil {
			return workflow.NodeOutcome{}, err
		}
	}
	paused, pauseErr := runtime.worker.handleDecisionIfPresent(ctx, runtime.target, runtime.ghClient, runtime.issue, runtime.profileName, runtime.progress, runtime.decisionPath, runtime.logger)
	if pauseErr != nil {
		return workflow.NodeOutcome{}, pauseErr
	}
	if paused {
		return workflow.NodeOutcome{Paused: true}, nil
	}
	return workflow.NodeOutcome{Session: detected, ExitCode: result.ExitCode}, nil
}

func (runtime *nodeRunner) Commands(ctx context.Context, node workflow.Node, attempt int) (workflow.NodeOutcome, error) {
	if len(node.Run) == 0 {
		return workflow.NodeOutcome{}, nil
	}
	runtime.progress.Advance(ctx, nodeLabel(node))
	records := make([]workflow.Evidence, 0, len(node.Run))
	exitCode := 0
	for _, command := range node.Run {
		result, runErr := runtime.worker.runShell(ctx, command, execx.Options{
			Dir:     runtime.wtDir,
			Env:     runtime.agentEnv,
			Timeout: runtime.reviewTimeout,
			Stream:  runtime.logger.Writer(),
		})
		code := result.ExitCode
		if runErr != nil && code == 0 {
			code = 1
		}
		output := execx.Tail(result.Stdout+"\n"+result.Stderr, 25)
		records = append(records, workflow.Evidence{Command: command, ExitCode: code, Output: output})
		if node.Evidence {
			runtime.evidence = append(runtime.evidence, prompt.VerificationRecord{Command: command, ExitCode: code, Output: output})
		}
		if code != 0 {
			exitCode = code
			if node.Evidence {
				detail := output
				if runErr != nil {
					detail = execx.Tail(strings.TrimSpace(detail+"\n"+runErr.Error()), 120)
				}
				runtime.lastFailure = fmt.Sprintf("%s\n%s", command, detail)
			}
			break
		}
	}
	return workflow.NodeOutcome{ExitCode: exitCode, Evidence: records}, nil
}

func (runtime *nodeRunner) Ask(ctx context.Context, node workflow.Node) (bool, error) {
	if runtime.answer != "" {
		return false, nil
	}
	question := node.Question
	if question == "" {
		question = "自动流程需要你的确认后继续。"
	}
	runtime.worker.comment(ctx, runtime.ghClient, runtime.issue.Number, "## 需要你的确认\n\n"+question, runtime.logger)
	runtime.worker.labels(ctx, runtime.ghClient, runtime.issue.Number, []string{runtime.target.Labels.NeedsHuman}, []string{runtime.target.Labels.Running}, runtime.logger)
	runtime.progress.Finish(ctx, "needs-human", "等待人工确认")
	return true, nil
}

func (runtime *nodeRunner) buildPrompt(node workflow.Node) (string, time.Duration, error) {
	if node.Prompt != "" {
		return node.Prompt, runtime.implTimeout, nil
	}
	switch node.Preset {
	case workflow.PresetInitial:
		if runtime.answer != "" {
			return prompt.BuildContinue(runtime.opts), runtime.implTimeout, nil
		}
		return prompt.BuildInitial(runtime.opts), runtime.implTimeout, nil
	case workflow.PresetReview:
		opts := runtime.opts
		opts.Verification = runtime.evidence
		if runtime.taskReport != nil {
			report, reportErr := runtime.taskReport()
			if reportErr != nil {
				runtime.logger.Printf("warning: aggregate task logs for review: %v", reportErr)
			} else {
				opts.TaskLogReport = report.Summary()
				opts.TaskLogRepeated = report.MaxRepeats()
			}
		}
		return prompt.BuildReview(opts), runtime.reviewTimeout, nil
	case workflow.PresetVerifyFix:
		opts := runtime.opts
		opts.VerifyFailure = runtime.lastFailure
		return prompt.BuildVerifyFix(opts), runtime.reviewTimeout, nil
	case workflow.PresetTaskLog:
		return prompt.BuildTaskLog(runtime.opts), runtime.taskLogTimeout, nil
	case "":
		return prompt.BuildInitial(runtime.opts), runtime.implTimeout, nil
	default:
		return "", 0, fmt.Errorf("node %q: preset %q cannot run inside a workflow", node.ID, node.Preset)
	}
}

func (runtime *nodeRunner) saveSession(ctx context.Context, nodeID, session string) error {
	if runtime.meta.Nodes == nil {
		runtime.meta.Nodes = map[string]string{}
	}
	runtime.meta.Nodes[nodeID] = session
	if nodeID == "implement" {
		runtime.meta.Session = session
	}
	body := metadata.UpsertIssueMetadata(runtime.issue.Body, *runtime.meta)
	if err := runtime.ghClient.EditIssueBody(ctx, runtime.issue.Number, body); err != nil {
		return err
	}
	runtime.issue.Body = body
	runtime.logger.Printf("saved session %s for node %q", session, nodeID)
	return nil
}

func nodeLabel(node workflow.Node) string {
	switch node.Type {
	case workflow.NodeAgent:
		return "执行节点 " + node.ID
	case workflow.NodeRun:
		return "运行节点 " + node.ID
	case workflow.NodeApproval:
		return "等待确认 " + node.ID
	default:
		return "节点 " + node.ID
	}
}
