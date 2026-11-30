package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/agent"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/effective"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	"github.com/paipaipai666/issue-autosync/internal/tasklog"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

func profileOutcome(profile config.ProfileConfig) workflow.Outcome {
	return effective.Outcome(profile)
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
	reviewFindings []string
	runID          string
}

func (runtime *nodeRunner) Digest() string { return runtime.worker.treeDigest(runtime.wtDir) }

func (runtime *nodeRunner) Agent(ctx context.Context, node workflow.Node, path string, session string, attempt int) (workflow.NodeOutcome, error) {
	started := runtime.beginStep(node, path, attempt)
	exitCode := 1
	var output string
	var usage *runlog.Usage
	defer func() { runtime.endStep(node, path, attempt, started, &exitCode, output, usage) }()

	promptText, timeout, err := runtime.buildPrompt(node)
	if err != nil {
		return workflow.NodeOutcome{}, err
	}
	var before string
	if node.Focus != "" {
		before = runtime.Digest()
	}
	runtime.progress.Advance(ctx, progressStageFor(node))
	runtime.logger.Printf("running node %q (%s) for %s issue #%d", node.ID, runtime.runner.Name(), runtime.target.Repo, runtime.issue.Number)
	result, runErr := runtime.runner.Run(ctx, promptText, session, execx.Options{
		Dir:     runtime.wtDir,
		Env:     runtime.agentEnv,
		Timeout: timeout,
		Stream:  runtime.logger.Writer(),
	})
	logAgentTails(node.ID, result, runtime.logger)
	exitCode = result.ExitCode
	output = execx.Tail(result.Stdout+"\n"+result.Stderr, 80)
	if reported, ok := runtime.runner.Usage(result.Stdout); ok {
		usage = &reported
	}
	if runErr != nil {
		return workflow.NodeOutcome{}, runErr
	}
	if err := runtime.recordFocus(ctx, node, before, result.Stdout); err != nil {
		return workflow.NodeOutcome{}, err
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

func (runtime *nodeRunner) Commands(ctx context.Context, node workflow.Node, path string, attempt int) (workflow.NodeOutcome, error) {
	started := runtime.beginStep(node, path, attempt)
	exitCode := 0
	var combined strings.Builder
	defer func() { runtime.endStep(node, path, attempt, started, &exitCode, combined.String(), nil) }()
	if len(node.Run) == 0 {
		return workflow.NodeOutcome{}, nil
	}
	runtime.progress.Advance(ctx, progressStageFor(node))
	records := make([]workflow.Evidence, 0, len(node.Run))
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
		combined.WriteString(fmt.Sprintf("%s: exit %d\n%s\n", command, code, output))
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

func (runtime *nodeRunner) Ask(ctx context.Context, node workflow.Node, path string) (bool, error) {
	if runtime.answer != "" {
		return false, nil
	}
	started := runtime.beginStep(node, path, 0)
	exitCode := 0
	defer func() { runtime.endStep(node, path, 0, started, &exitCode, "", nil) }()
	question := node.Question
	if question == "" {
		question = "自动流程需要你的确认后继续。"
	}
	runtime.worker.comment(ctx, runtime.ghClient, runtime.issue.Number, "## 需要你的确认\n\n"+question, runtime.logger)
	runtime.worker.labels(ctx, runtime.ghClient, runtime.issue.Number, []string{runtime.target.Labels.NeedsHuman}, []string{runtime.target.Labels.Running}, runtime.logger)
	runtime.progress.Finish(ctx, "needs-human", "等待人工确认")
	exitCode = 1
	return true, nil
}

func (runtime *nodeRunner) beginStep(node workflow.Node, path string, attempt int) time.Time {
	started := runtime.worker.now()
	if runtime.runID == "" {
		return started
	}
	if runtime.worker.Live != nil {
		runtime.worker.Live.Step(runtime.runID, path, string(node.Type), started)
	}
	if runtime.worker.RunLog != nil {
		event := runlog.Event{
			Type: runlog.EventStepStarted, ID: runtime.runID, Time: started,
			Path: path, Node: node.ID, NodeType: string(node.Type), Attempt: attempt,
		}
		if err := runtime.worker.RunLog.Write(event); err != nil {
			runtime.logger.Printf("warning: record step start for %q: %v", path, err)
		}
	}
	return started
}

func (runtime *nodeRunner) endStep(node workflow.Node, path string, attempt int, started time.Time, exitCode *int, output string, usage *runlog.Usage) {
	if runtime.runID == "" || runtime.worker.RunLog == nil {
		return
	}
	finished := runtime.worker.now()
	event := runlog.Event{
		Type: runlog.EventStepFinished, ID: runtime.runID, Time: finished,
		Path: path, Node: node.ID, NodeType: string(node.Type), Attempt: attempt,
		Exit: exitCode, Duration: finished.Sub(started), Output: tailChars(output, stepOutputChars),
	}
	if err := runtime.worker.RunLog.Write(event); err != nil {
		runtime.logger.Printf("warning: record step finish for %q: %v", path, err)
	}
	if usage == nil {
		return
	}
	usageEvent := runlog.Event{Type: runlog.EventUsage, ID: runtime.runID, Time: finished, Path: path, Usage: usage}
	if err := runtime.worker.RunLog.Write(usageEvent); err != nil {
		runtime.logger.Printf("warning: record usage for %q: %v", path, err)
	}
}

const stepOutputChars = 4096

func tailChars(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}

func (runtime *nodeRunner) recordFocus(ctx context.Context, node workflow.Node, before, stdout string) error {
	if node.Focus == "" {
		return nil
	}
	after := runtime.Digest()
	if after != before {
		gateMode := runtime.worker.Config.EffectiveGateMode()
		if gateMode.Blocks() {
			return fmt.Errorf("narrow review node %q changed the working tree; reviewers report findings instead of editing", node.ID)
		}
		if gateMode.Observes() {
			runtime.logger.Printf("gate observe: narrow review node %q changed the working tree", node.ID)
			runtime.worker.comment(ctx, runtime.ghClient, runtime.issue.Number, fmt.Sprintf(
				"Gate observe: narrow review node `%s` changed the working tree; with `AUTOSYNC_GATES=enforce` this task would have failed instead of landing.",
				node.ID), runtime.logger)
		}
	}
	findings, found := prompt.ParseFindingsOutput(stdout)
	if !found {
		return fmt.Errorf("narrow review node %q printed no readable findings; a review the worker cannot read did not happen", node.ID)
	}
	if len(findings) == 0 {
		runtime.logger.Printf("narrow review node %q reported no findings", node.ID)
		return nil
	}
	text := prompt.RenderFindings(findings)
	runtime.reviewFindings = append(runtime.reviewFindings, text)
	if err := runtime.appendFindings(node.ID, text); err != nil {
		runtime.logger.Printf("warning: save findings for node %q: %v", node.ID, err)
	}
	return nil
}

func (runtime *nodeRunner) findingsDir() string {
	if runtime.worker.Config.LogDir == "" {
		return ""
	}
	return filepath.Join(runtime.worker.Config.LogDir, "findings")
}

func (runtime *nodeRunner) findingsPath(nodeID string) string {
	dir := runtime.findingsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, fmt.Sprintf("%d-%s.md", runtime.issue.Number, nodeID))
}

func (runtime *nodeRunner) appendFindings(nodeID, text string) error {
	path := runtime.findingsPath(nodeID)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

func (runtime *nodeRunner) findingsText() string {
	if len(runtime.reviewFindings) > 0 {
		return strings.Join(runtime.reviewFindings, "\n")
	}
	return readFindings(runtime.findingsDir(), runtime.issue.Number)
}

func readFindings(dir string, issueNumber int) string {
	if dir == "" {
		return ""
	}
	paths, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%d-*.md", issueNumber)))
	if err != nil || len(paths) == 0 {
		return ""
	}
	sort.Strings(paths)
	blocks := make([]string, 0, len(paths))
	for _, path := range paths {
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		node := strings.TrimSuffix(filepath.Base(path), ".md")
		node = strings.TrimPrefix(node, fmt.Sprintf("%d-", issueNumber))
		blocks = append(blocks, fmt.Sprintf("## %s\n\n%s", node, strings.TrimSpace(string(body))))
	}
	return strings.Join(blocks, "\n\n")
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
		opts.Focus = node.Focus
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
	case workflow.PresetApplyReview:
		opts := runtime.opts
		opts.ReviewFindings = runtime.findingsText()
		return prompt.BuildApplyReview(opts), runtime.reviewTimeout, nil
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

func progressStageFor(node workflow.Node) string {
	switch node.Type {
	case workflow.NodeRun:
		return "确定性验证门禁"
	case workflow.NodeApproval:
		return "提交并创建草稿 PR"
	}
	switch node.Preset {
	case workflow.PresetVerifyFix, workflow.PresetCIRepair:
		return "确定性验证门禁"
	case workflow.PresetReview, workflow.PresetApplyReview:
		return "独立代码审查"
	case workflow.PresetTaskLog:
		return "提交并创建草稿 PR"
	default:
		return "执行自动化任务"
	}
}
