package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/agent"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/version"
	"github.com/paipaipai666/issue-autosync/internal/workspace"
)

type Worker struct {
	Config    config.Config
	GH        *gh.Client
	Workspace *workspace.Manager
	Agent     agent.Runner
}

func New(cfg config.Config) (*Worker, error) {
	runner, err := agent.New(cfg)
	if err != nil {
		return nil, err
	}
	logger := log.Default()
	return &Worker{
		Config:    cfg,
		GH:        gh.New(cfg.Repo, cfg.GHCommand, cfg.DryRun, logger),
		Workspace: workspace.New(cfg, logger),
		Agent:     runner,
	}, nil
}

func (worker *Worker) Run(ctx context.Context) error {
	if worker.Config.DryRun {
		return worker.printDryRun(ctx)
	}

	pending, err := worker.GH.ListIssues(ctx, worker.Config.Labels.Pending)
	if err != nil {
		return fmt.Errorf("list pending issues: %w", err)
	}
	sort.Slice(pending, func(left, right int) bool {
		return pending[left].Number < pending[right].Number
	})
	for _, issue := range pending {
		if err := worker.ProcessIssue(ctx, issue, false, ""); err != nil {
			return err
		}
	}

	paused, err := worker.GH.ListIssues(ctx, worker.Config.Labels.NeedsHuman)
	if err != nil {
		return fmt.Errorf("list paused issues: %w", err)
	}
	sort.Slice(paused, func(left, right int) bool {
		return paused[left].Number < paused[right].Number
	})
	for _, issue := range paused {
		comments, err := worker.GH.Comments(ctx, issue.Number)
		if err != nil {
			return fmt.Errorf("read issue %d comments: %w", issue.Number, err)
		}
		answer, ok := FindDecisionReply(comments)
		if !ok {
			continue
		}
		if err := worker.ProcessIssue(ctx, issue, true, answer); err != nil {
			return err
		}
	}

	return nil
}

func (worker *Worker) ProcessIssue(ctx context.Context, issue gh.Issue, resume bool, answer string) error {
	logger, err := logging.New(worker.Config.LogDir, issue.Number)
	if err != nil {
		return err
	}
	defer logger.Close()

	meta, err := metadata.ParseIssueMetadata(issue.Body)
	if err != nil {
		worker.comment(ctx, issue.Number, fmt.Sprintf("无法读取任务信息，任务失败。\n\n`%s`", err.Error()), logger)
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.Failed}, []string{worker.Config.Labels.Running, worker.Config.Labels.NeedsHuman}, logger)
		return nil
	}

	comparison, compareErr := version.Compare(meta.Latest, meta.Current)
	if compareErr != nil {
		return worker.fail(ctx, issue.Number, "版本号无法比较。", compareErr, logger)
	}
	if comparison <= 0 {
		worker.comment(ctx, issue.Number, fmt.Sprintf("任务目标版本已经是 %s，无需更新。", meta.Current), logger)
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.Done}, []string{worker.Config.Labels.Pending, worker.Config.Labels.Running}, logger)
		return nil
	}

	if !resume {
		claimed, claimErr := worker.claim(ctx, issue.Number, logger)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			logger.Printf("issue #%d is already claimed or no longer pending", issue.Number)
			return nil
		}
	} else {
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.Running}, []string{worker.Config.Labels.NeedsHuman}, logger)
	}

	branch := worker.Config.BranchPrefix + version.Normalize(meta.Latest)
	if resume {
		logger.Printf("resuming issue #%d on branch %s", issue.Number, branch)
		if err := worker.Workspace.PrepareResume(ctx, branch); err != nil {
			return worker.fail(ctx, issue.Number, "恢复工作区失败。", err, logger)
		}
	} else {
		logger.Printf("starting issue #%d on branch %s", issue.Number, branch)
		if err := worker.Workspace.PrepareNewBranch(ctx, branch, meta.Commit); err != nil {
			return worker.fail(ctx, issue.Number, "准备工作区失败。", err, logger)
		}
	}

	if err := os.Remove(worker.Workspace.DecisionPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return worker.fail(ctx, issue.Number, "清理旧决策文件失败。", err, logger)
	}

	var taskPrompt string
	if resume {
		taskPrompt = prompt.Continue(prompt.ContinueOptions{
			Options: prompt.Options{
				IssueNumber: issue.Number,
				Current:     meta.Current,
				Latest:      meta.Latest,
				Commit:      meta.Commit,
			},
			Answers: answer,
		})
	} else {
		taskPrompt = prompt.Initial(prompt.Options{
			IssueNumber: issue.Number,
			Current:     meta.Current,
			Latest:      meta.Latest,
			Commit:      meta.Commit,
		})
	}
	session := ""
	if resume {
		session = meta.Session
	}
	logger.Printf("running %s for issue #%d (%s -> %s)", worker.Agent.Name(), issue.Number, meta.Current, meta.Latest)
	result, agentErr := worker.Agent.Run(ctx, taskPrompt, session)
	if result.Stdout != "" {
		logger.Printf("agent stdout tail:\n%s", execx.Tail(result.Stdout, 120))
	}
	if result.Stderr != "" {
		logger.Printf("agent stderr tail:\n%s", execx.Tail(result.Stderr, 120))
	}
	if agentErr != nil {
		return worker.fail(ctx, issue.Number, "Agent 执行失败。", agentErr, logger)
	}
	if detected := worker.Agent.SessionID(result.Stdout); detected != "" && detected != meta.Session {
		meta.Session = detected
		body, err := metadata.ReplaceIssueMetadata(issue.Body, meta)
		if err != nil {
			return worker.fail(ctx, issue.Number, "保存会话失败。", err, logger)
		}
		if err := worker.GH.EditIssueBody(ctx, issue.Number, body); err != nil {
			return worker.fail(ctx, issue.Number, "保存会话失败。", err, logger)
		}
		logger.Printf("saved session %s", detected)
	}

	if decision, ok, decisionErr := readDecision(worker.Workspace.DecisionPath()); decisionErr != nil {
		return worker.fail(ctx, issue.Number, "决策文件无法解析。", decisionErr, logger)
	} else if ok {
		body, renderErr := metadata.RenderDecisionComment(decision)
		if renderErr != nil {
			return worker.fail(ctx, issue.Number, "决策文件格式不正确。", renderErr, logger)
		}
		worker.comment(ctx, issue.Number, body+"\n\n<!-- dsh-decision -->", logger)
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.NeedsHuman}, []string{worker.Config.Labels.Running}, logger)
		return nil
	}

	if result.ExitCode != 0 {
		return worker.fail(ctx, issue.Number, "Agent 没有成功完成。", fmt.Errorf("exit code %d", result.ExitCode), logger)
	}

	diffOK, diffOutput := worker.Workspace.DiffCheck(ctx)
	if !diffOK {
		return worker.fail(ctx, issue.Number, "工作区存在空白字符或冲突标记问题。", errors.New(diffOutput), logger)
	}

	reviewPrompt := prompt.Review(prompt.ReviewOptions{
		Options: prompt.Options{
			IssueNumber: issue.Number,
			Current:     meta.Current,
			Latest:      meta.Latest,
			Commit:      meta.Commit,
		},
		BaseBranch: worker.Config.BaseBranch,
	})
	logger.Printf("running review for issue #%d", issue.Number)
	reviewResult, reviewErr := worker.Agent.Run(ctx, reviewPrompt, "")
	if reviewResult.Stdout != "" {
		logger.Printf("review stdout tail:\n%s", execx.Tail(reviewResult.Stdout, 120))
	}
	if reviewResult.Stderr != "" {
		logger.Printf("review stderr tail:\n%s", execx.Tail(reviewResult.Stderr, 120))
	}
	if reviewErr != nil {
		return worker.fail(ctx, issue.Number, "代码审查执行失败。", reviewErr, logger)
	}
	if decision, ok, decisionErr := readDecision(worker.Workspace.DecisionPath()); decisionErr != nil {
		return worker.fail(ctx, issue.Number, "决策文件无法解析。", decisionErr, logger)
	} else if ok {
		body, renderErr := metadata.RenderDecisionComment(decision)
		if renderErr != nil {
			return worker.fail(ctx, issue.Number, "决策文件格式不正确。", renderErr, logger)
		}
		worker.comment(ctx, issue.Number, body+"\n\n<!-- dsh-decision -->", logger)
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.NeedsHuman}, []string{worker.Config.Labels.Running}, logger)
		return nil
	}
	if reviewResult.ExitCode != 0 {
		return worker.fail(ctx, issue.Number, "代码审查没有成功完成。", fmt.Errorf("exit code %d", reviewResult.ExitCode), logger)
	}
	diffOK, diffOutput = worker.Workspace.DiffCheck(ctx)
	if !diffOK {
		return worker.fail(ctx, issue.Number, "代码审查后工作区存在空白字符或冲突标记问题。", errors.New(diffOutput), logger)
	}

	logPrompt := prompt.TaskLog(prompt.TaskLogOptions{
		IssueNumber: issue.Number,
		Current:     meta.Current,
		Latest:      meta.Latest,
		Commit:      meta.Commit,
		Agent:       worker.Agent.Name(),
	})
	logResult, logErr := worker.Agent.Run(ctx, logPrompt, meta.Session)
	if logErr != nil {
		logger.Printf("task log skipped for issue #%d: %v", issue.Number, logErr)
	} else {
		if logResult.Stdout != "" {
			logger.Printf("task log stdout tail:\n%s", execx.Tail(logResult.Stdout, 40))
		}
		if logResult.ExitCode != 0 {
			logger.Printf("task log agent exited with code %d", logResult.ExitCode)
		}
	}

	if err := worker.saveTaskLog(issue.Number, logger); err != nil {
		return worker.fail(ctx, issue.Number, "保存任务日志失败。", err, logger)
	}

	changed, err := worker.Workspace.CommitAll(ctx, fmt.Sprintf("chore: apply automated changes for issue #%d", issue.Number))
	if err != nil {
		return worker.fail(ctx, issue.Number, "提交任务结果失败。", err, logger)
	}
	if !changed {
		worker.comment(ctx, issue.Number, "Agent 完成，但没有产生任何修改。", logger)
		worker.labels(ctx, issue.Number, []string{worker.Config.Labels.Done}, []string{worker.Config.Labels.Running}, logger)
		return nil
	}

	if err := worker.Workspace.PushBranch(ctx, branch); err != nil {
		return worker.fail(ctx, issue.Number, "推送分支失败。", err, logger)
	}

	pr, err := worker.ensureDraftPR(ctx, issue, meta, branch)
	if err != nil {
		return worker.fail(ctx, issue.Number, "创建草稿 PR 失败。", err, logger)
	}
	if pr.URL != "" {
		worker.comment(ctx, issue.Number, fmt.Sprintf("已创建草稿 PR: %s", pr.URL), logger)
	}
	worker.labels(ctx, issue.Number, []string{worker.Config.Labels.Done}, []string{worker.Config.Labels.Running}, logger)
	return nil
}

func (worker *Worker) claim(ctx context.Context, number int, logger *logging.Logger) (bool, error) {
	current, err := worker.GH.ViewIssue(ctx, number)
	if err != nil {
		return false, err
	}
	if gh.HasLabel(current, worker.Config.Labels.Running) || !gh.HasLabel(current, worker.Config.Labels.Pending) {
		return false, nil
	}
	logger.Printf("claiming issue #%d", number)
	if err := worker.GH.EditLabels(ctx, number, []string{worker.Config.Labels.Running}, []string{worker.Config.Labels.Pending}); err != nil {
		return false, err
	}
	return true, nil
}

func (worker *Worker) saveTaskLog(issueNumber int, logger *logging.Logger) error {
	source := filepath.Join(worker.Config.Workspace, ".dsh-task-log.md")
	data, err := os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) == "" {
		return os.Remove(source)
	}
	if worker.Config.LogDir == "" {
		return errors.New("AUTOSYNC_LOG_DIR is empty")
	}
	dir := filepath.Join(worker.Config.LogDir, "task-logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	base := fmt.Sprintf("%s-issue-%d", time.Now().Format("2006-01-02"), issueNumber)
	for suffix := 1; ; suffix++ {
		name := base + ".md"
		if suffix > 1 {
			name = fmt.Sprintf("%s-%d.md", base, suffix)
		}
		destination := filepath.Join(dir, name)
		if _, statErr := os.Stat(destination); errors.Is(statErr, os.ErrNotExist) {
			if err := os.WriteFile(destination, data, 0o600); err != nil {
				return err
			}
			if err := os.Remove(source); err != nil {
				return err
			}
			if logger != nil {
				logger.Printf("saved task log %s", destination)
			}
			return nil
		} else if statErr != nil {
			return statErr
		}
	}
}

func (worker *Worker) ensureDraftPR(ctx context.Context, issue gh.Issue, meta metadata.IssueMetadata, branch string) (gh.PullRequest, error) {
	existing, err := worker.GH.FindDraftPR(ctx, branch)
	if err != nil {
		return gh.PullRequest{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	body := fmt.Sprintf("Automated task for issue #%d.\n\n- Current: `%s`\n- Latest: `%s`\n- Upstream commit: `%s`\n- Issue: %s\n\nThis PR was created as a draft by issue-autosync. Review and merge manually.", issue.Number, meta.Current, meta.Latest, meta.Commit, issue.URL)
	return worker.GH.CreateDraftPR(ctx, worker.Config.BaseBranch, branch, fmt.Sprintf("Automated task for issue #%d", issue.Number), body)
}

func (worker *Worker) fail(ctx context.Context, number int, message string, cause error, logger *logging.Logger) error {
	logger.Printf("issue #%d failed: %v", number, cause)
	detail := strings.TrimSpace(cause.Error())
	if detail == "" {
		detail = "unknown error"
	}
	worker.comment(ctx, number, fmt.Sprintf("%s\n\n```\n%s\n```", message, execx.Tail(detail, 40)), logger)
	worker.labels(ctx, number, []string{worker.Config.Labels.Failed}, []string{worker.Config.Labels.Running, worker.Config.Labels.NeedsHuman}, logger)
	return nil
}

func (worker *Worker) comment(ctx context.Context, number int, body string, logger *logging.Logger) {
	if err := worker.GH.Comment(ctx, number, body); err != nil {
		logger.Printf("comment issue #%d failed: %v", number, err)
	}
}

func (worker *Worker) labels(ctx context.Context, number int, add, remove []string, logger *logging.Logger) {
	if err := worker.GH.EditLabels(ctx, number, add, remove); err != nil {
		logger.Printf("edit labels for issue #%d failed: %v", number, err)
	}
}

func (worker *Worker) printDryRun(ctx context.Context) error {
	issues, err := worker.GH.ListIssues(ctx, worker.Config.Labels.Pending)
	if err != nil {
		return err
	}
	if len(issues) == 0 {
		fmt.Println("no pending issue tasks")
		return nil
	}
	for _, issue := range issues {
		meta, metaErr := metadata.ParseIssueMetadata(issue.Body)
		if metaErr != nil {
			fmt.Printf("issue #%d metadata error: %v\n", issue.Number, metaErr)
			continue
		}
		fmt.Printf("issue #%d: %s -> %s (%s)\n", issue.Number, meta.Current, meta.Latest, meta.Commit)
		fmt.Printf("branch: %s%s\n\n", worker.Config.BranchPrefix, version.Normalize(meta.Latest))
		fmt.Println(prompt.Initial(prompt.Options{IssueNumber: issue.Number, Current: meta.Current, Latest: meta.Latest, Commit: meta.Commit}))
	}
	return nil
}

func readDecision(path string) (metadata.Decision, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return metadata.Decision{}, false, nil
	}
	if err != nil {
		return metadata.Decision{}, false, err
	}
	var decision metadata.Decision
	if err := json.Unmarshal(data, &decision); err != nil {
		return metadata.Decision{}, false, err
	}
	if err := metadata.ValidateDecision(decision); err != nil {
		return metadata.Decision{}, false, err
	}
	return decision, true, nil
}

func FindDecisionReply(comments []gh.Comment) (string, bool) {
	lastDecision := -1
	for index, comment := range comments {
		if strings.Contains(comment.Body, "<!-- dsh-decision -->") {
			lastDecision = index
		}
	}
	if lastDecision < 0 {
		return "", false
	}
	for index := lastDecision + 1; index < len(comments); index++ {
		comment := comments[index]
		if metadata.IsWorkerComment(comment.Body) {
			continue
		}
		if comment.AuthorAssociation != "OWNER" && comment.AuthorAssociation != "MEMBER" && comment.AuthorAssociation != "COLLABORATOR" {
			continue
		}
		if strings.TrimSpace(comment.Body) != "" {
			return strings.TrimSpace(comment.Body), true
		}
	}
	return "", false
}
