package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/notify"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
)

type feedbackItem struct {
	ts   time.Time
	raw  string
	line string
}

// FindUnhandledPRFeedback collects maintainer comments, reviews, and inline diff notes
// posted after the most recent <!-- dsh-pr-handled --> worker marker.
func FindUnhandledPRFeedback(pr gh.PullRequest, issueComments []gh.Comment, reviews []gh.PRReview, inlineComments []gh.PRReviewComment) (string, bool) {
	var cutoff time.Time
	var cutoffRaw string
	for _, c := range issueComments {
		if !metadata.IsPRHandledComment(c.Body) {
			continue
		}
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(c.CreatedAt)); err == nil {
			if parsed.After(cutoff) {
				cutoff = parsed
			}
		} else if c.CreatedAt > cutoffRaw {
			cutoffRaw = c.CreatedAt
		}
	}

	var items []feedbackItem
	afterCutoff := func(rawTS string) (time.Time, bool) {
		trimmed := strings.TrimSpace(rawTS)
		if !cutoff.IsZero() {
			parsed, err := time.Parse(time.RFC3339, trimmed)
			if err != nil {
				return time.Time{}, false
			}
			return parsed, parsed.After(cutoff)
		}
		if cutoffRaw != "" {
			return time.Time{}, trimmed > cutoffRaw
		}
		parsed, _ := time.Parse(time.RFC3339, trimmed)
		return parsed, true
	}

	for _, c := range issueComments {
		if metadata.IsWorkerComment(c.Body) || metadata.IsPRHandledComment(c.Body) {
			continue
		}
		if !isMaintainerAssociation(c.AuthorAssociation) {
			continue
		}
		body := strings.TrimSpace(c.Body)
		if body == "" {
			continue
		}
		ts, ok := afterCutoff(c.CreatedAt)
		if !ok {
			continue
		}
		author := fallbackAuthor(c.User.Login)
		items = append(items, feedbackItem{
			ts:   ts,
			raw:  c.CreatedAt,
			line: fmt.Sprintf("[PR Comment] @%s: %s", author, body),
		})
	}

	for _, r := range reviews {
		if metadata.IsWorkerComment(r.Body) || !isMaintainerAssociation(r.AuthorAssociation) {
			continue
		}
		state := strings.ToUpper(strings.TrimSpace(r.State))
		if state != "CHANGES_REQUESTED" && state != "COMMENTED" {
			continue
		}
		body := strings.TrimSpace(r.Body)
		if body == "" {
			continue
		}
		ts, ok := afterCutoff(r.SubmittedAt)
		if !ok {
			continue
		}
		author := fallbackAuthor(r.User.Login)
		items = append(items, feedbackItem{
			ts:   ts,
			raw:  r.SubmittedAt,
			line: fmt.Sprintf("[Review %s] @%s: %s", state, author, body),
		})
	}

	for _, ic := range inlineComments {
		if metadata.IsWorkerComment(ic.Body) || !isMaintainerAssociation(ic.AuthorAssociation) {
			continue
		}
		body := strings.TrimSpace(ic.Body)
		if body == "" {
			continue
		}
		ts, ok := afterCutoff(ic.CreatedAt)
		if !ok {
			continue
		}
		author := fallbackAuthor(ic.User.Login)
		loc := ic.Path
		if ic.Line > 0 {
			loc = fmt.Sprintf("%s:%d", ic.Path, ic.Line)
		}
		items = append(items, feedbackItem{
			ts:   ts,
			raw:  ic.CreatedAt,
			line: fmt.Sprintf("[%s] @%s: %s", loc, author, body),
		})
	}

	if len(items) == 0 {
		return "", false
	}

	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].ts.IsZero() && !items[j].ts.IsZero() && !items[i].ts.Equal(items[j].ts) {
			return items[i].ts.Before(items[j].ts)
		}
		return items[i].raw < items[j].raw
	})

	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = item.line
	}
	return strings.Join(lines, "\n\n"), true
}

func isMaintainerAssociation(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	default:
		return false
	}
}

func fallbackAuthor(login string) string {
	trimmed := strings.TrimSpace(login)
	if trimmed == "" {
		return "maintainer"
	}
	return trimmed
}

// DispatchWebhookPRUnlocked inspects an open PR and applies any unhandled maintainer review feedback.
func (worker *Worker) DispatchWebhookPRUnlocked(ctx context.Context, repoName string, prNumber int) error {
	if prNumber <= 0 {
		return nil
	}
	target, err := worker.findRepoTarget(repoName)
	if err != nil {
		return err
	}
	ghClient := worker.ghClient(target.Repo)
	pr, err := ghClient.ViewPR(ctx, prNumber)
	if err != nil {
		return fmt.Errorf("view %s PR #%d: %w", target.Repo, prNumber, err)
	}
	return worker.ProcessTargetPRFeedback(ctx, target, pr)
}

// ProcessTargetPRFeedback checks out the PR branch, applies unhandled maintainer review feedback,
// re-runs review and verification gates, pushes updates, and marks feedback handled.
func (worker *Worker) ProcessTargetPRFeedback(ctx context.Context, target config.RepoTarget, pr gh.PullRequest) error {
	if pr.IsCrossRepository || !strings.EqualFold(strings.TrimSpace(pr.State), "open") {
		return nil
	}
	profileName, profile, issueNumber, ok := worker.resolvePRProfile(target, pr)
	if !ok || !profile.ShouldAllowPRFeedback() {
		return nil
	}

	ghClient := worker.ghClient(target.Repo)
	feedback, hasFeedback, err := worker.fetchUnhandledPRFeedback(ctx, ghClient, pr)
	if err != nil || !hasFeedback {
		return err
	}

	logger, err := logging.NewForRepo(worker.logDir(), target.Repo+"-pr", pr.Number)
	if err != nil {
		return err
	}
	defer logger.Close()

	logger.Printf("processing review feedback on %s PR #%d (branch=%s, profile=%s)", target.Repo, pr.Number, pr.HeadRefName, profileName)

	failPR := func(message string, cause error) error {
		logger.Printf("%s PR #%d feedback failed: %v", target.Repo, pr.Number, cause)
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		detail := execx.Tail(strings.TrimSpace(cause.Error()), 40)
		if detail == "" {
			detail = "unknown error"
		}
		worker.comment(cleanupCtx, ghClient, pr.Number, fmt.Sprintf("%s\n\n```\n%s\n```\n\n<!-- dsh-pr-handled -->", message, detail), logger)
		if worker.Workspace != nil {
			_ = worker.Workspace.CleanupPRWorktree(cleanupCtx, target, pr.Number)
		}
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventFailed,
			Repo:        target.Repo,
			IssueNumber: pr.Number,
			IssueTitle:  pr.Title,
			IssueURL:    pr.URL,
			PRURL:       pr.URL,
			Profile:     profileName,
			Message:     fmt.Sprintf("PR #%d feedback failed: %s", pr.Number, message),
			Timestamp:   worker.now().UTC(),
		}, logger)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}

	wtDir, err := worker.Workspace.PreparePRWorktree(ctx, target, pr.Number, pr.HeadRefName)
	if err != nil {
		return failPR("准备 PR 工作区失败。", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 30*time.Second)
		defer cancel()
		_ = worker.Workspace.CleanupPRWorktree(cleanupCtx, target, pr.Number)
	}()

	if target.AllowInRepoConfig {
		inRepo, found, cfgErr := worker.loadInRepoConfig(ctx, target, wtDir, logger)
		if cfgErr != nil {
			return failPR("仓库内配置文件校验失败。", cfgErr)
		}
		if found {
			profile = config.MergeInRepoProfile(profile, inRepo, profileName)
		}
	}

	decisionFile := worker.decisionFileName()
	decisionPath := filepath.Join(wtDir, decisionFile)
	if err := os.Remove(decisionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return failPR("清理旧决策文件失败。", err)
	}

	agentEnv := worker.prepareAgentEnv()
	implTimeout, reviewTimeout, _ := worker.resolveTimeouts(profile)

	if err := worker.ensureProfileDeps(ctx, wtDir, profile, agentEnv, implTimeout, logger); err != nil {
		return failPR("准备项目依赖失败。", err)
	}
	if err := worker.runShellCommands(ctx, wtDir, "setup", profile.SetupCommands, agentEnv, implTimeout, logger); err != nil {
		return failPR("执行初始化命令失败。", err)
	}

	runner, err := worker.agentRunner(profile.Agent)
	if err != nil {
		return failPR("初始化 Agent 失败。", err)
	}

	promptOpts := prompt.TaskPromptOptions{
		Mode:               profile.Mode,
		Repo:               target.Repo,
		BaseBranch:         target.BaseBranch,
		IssueNumber:        issueNumber,
		PRNumber:           pr.Number,
		PRTitle:            pr.Title,
		PRFeedback:         feedback,
		ReadFiles:          profile.ReadFiles,
		Instructions:       profile.Instructions,
		ReviewInstructions: profile.ReviewInstructions,
		VerifyCommands:     profile.VerifyCommands,
		DecisionFile:       decisionFile,
		Agent:              runner.Name(),
	}

	fbPrompt := prompt.BuildPRFeedback(promptOpts)
	result, agentErr := runner.Run(ctx, fbPrompt, "", execx.Options{
		Dir:     wtDir,
		Env:     agentEnv,
		Timeout: implTimeout,
		Stream:  logger.Writer(),
	})
	logAgentTails("pr-feedback", result, logger)
	if agentErr != nil {
		return failPR("PR 审查意见修复执行失败。", agentErr)
	}

	if decision, ok, decErr := readDecision(decisionPath); decErr != nil {
		return failPR("决策文件无法解析。", decErr)
	} else if ok {
		body, renderErr := metadata.RenderDecisionComment(decision)
		if renderErr != nil {
			return failPR("决策文件格式不正确。", renderErr)
		}
		worker.comment(ctx, ghClient, pr.Number, body+"\n\n<!-- dsh-decision -->\n<!-- dsh-pr-handled -->", logger)
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventNeedsHuman,
			Repo:        target.Repo,
			IssueNumber: pr.Number,
			IssueTitle:  pr.Title,
			IssueURL:    pr.URL,
			PRURL:       pr.URL,
			Profile:     profileName,
			Message:     fmt.Sprintf("PR #%d needs decision: %s", pr.Number, decision.Questions[0].Question),
			Timestamp:   worker.now().UTC(),
		}, logger)
		return nil
	}

	if result.ExitCode != 0 {
		return failPR("Agent 处理 PR 审查意见未成功。", fmt.Errorf("exit code %d", result.ExitCode))
	}
	if diffOK, diffOut := worker.Workspace.DiffCheckIn(ctx, wtDir); !diffOK {
		return failPR("工作区存在空白字符或冲突标记问题。", errors.New(diffOut))
	}

	if profile.ShouldRunReview() {
		reviewPrompt := prompt.BuildReview(promptOpts)
		revRes, revErr := runner.Run(ctx, reviewPrompt, "", execx.Options{
			Dir:     wtDir,
			Env:     agentEnv,
			Timeout: reviewTimeout,
			Stream:  logger.Writer(),
		})
		logAgentTails("pr-review", revRes, logger)
		if revErr != nil {
			return failPR("PR 代码审查失败。", revErr)
		}
		if revRes.ExitCode != 0 {
			return failPR("PR 代码审查未成功完成。", fmt.Errorf("exit code %d", revRes.ExitCode))
		}
		if diffOK, diffOut := worker.Workspace.DiffCheckIn(ctx, wtDir); !diffOK {
			return failPR("代码审查后存在空白字符或冲突标记问题。", errors.New(diffOut))
		}
	}

	if len(profile.VerifyCommands) > 0 {
		for attempt := 0; ; attempt++ {
			verifyErr := worker.runShellCommands(ctx, wtDir, "verify", profile.VerifyCommands, agentEnv, reviewTimeout, logger)
			if verifyErr == nil {
				break
			}
			if attempt >= worker.Config.VerifyMaxRetries {
				return failPR("PR 更新后本地验证门禁未通过。", verifyErr)
			}
			promptOpts.VerifyFailure = execx.Tail(verifyErr.Error(), 120)
			fixRes, fixErr := runner.Run(ctx, prompt.BuildVerifyFix(promptOpts), "", execx.Options{
				Dir:     wtDir,
				Env:     agentEnv,
				Timeout: reviewTimeout,
				Stream:  logger.Writer(),
			})
			logAgentTails("pr-verify-fix", fixRes, logger)
			if fixErr != nil {
				return failPR("PR 验证自愈修复执行失败。", fixErr)
			}
			if fixRes.ExitCode != 0 {
				return failPR("PR 验证自愈修复未成功。", fmt.Errorf("exit code %d", fixRes.ExitCode))
			}
		}
	}

	controlFiles := []string{decisionFile, ".dsh-task-log.md", ".dsh-report.md"}
	changed, err := worker.Workspace.ValidateAndCommitIn(ctx, wtDir, fmt.Sprintf("chore: address review feedback on PR #%d", pr.Number), controlFiles, profile.ForbiddenPaths, profile.MaxFileSizeBytes)
	if err != nil {
		return failPR("提交 PR 更新失败。", err)
	}
	if !changed {
		worker.comment(ctx, ghClient, pr.Number, "已检查最新审查意见，当前分支无需额外代码修改。\n\n<!-- dsh-pr-handled -->", logger)
		return nil
	}
	if err := worker.Workspace.PushBranchIn(ctx, wtDir, pr.HeadRefName); err != nil {
		return failPR("推送 PR 更新分支失败。", err)
	}

	worker.comment(ctx, ghClient, pr.Number, fmt.Sprintf("已根据最新审查意见更新分支 `%s`。\n\n<!-- dsh-pr-handled -->", pr.HeadRefName), logger)
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventDone,
		Repo:        target.Repo,
		IssueNumber: pr.Number,
		IssueTitle:  pr.Title,
		IssueURL:    pr.URL,
		PRURL:       pr.URL,
		Profile:     profileName,
		Message:     fmt.Sprintf("Pushed review updates to %s.", pr.HeadRefName),
		Timestamp:   worker.now().UTC(),
	}, logger)
	return nil
}

func (worker *Worker) fetchUnhandledPRFeedback(ctx context.Context, ghClient RepoGitHub, pr gh.PullRequest) (string, bool, error) {
	comments, err := ghClient.Comments(ctx, pr.Number)
	if err != nil {
		return "", false, fmt.Errorf("read PR #%d comments: %w", pr.Number, err)
	}
	reviews, err := ghClient.PRReviews(ctx, pr.Number)
	if err != nil {
		return "", false, fmt.Errorf("read PR #%d reviews: %w", pr.Number, err)
	}
	inline, err := ghClient.PRReviewComments(ctx, pr.Number)
	if err != nil {
		return "", false, fmt.Errorf("read PR #%d review comments: %w", pr.Number, err)
	}
	feedback, ok := FindUnhandledPRFeedback(pr, comments, reviews, inline)
	return feedback, ok, nil
}

func (worker *Worker) resolvePRProfile(target config.RepoTarget, pr gh.PullRequest) (string, config.ProfileConfig, int, bool) {
	prMeta, hasMeta := metadata.ParsePRMetadata(pr.Body)
	if hasMeta && prMeta.Profile != "" {
		prof, err := worker.Config.ResolveProfile(prMeta.Profile)
		if err == nil {
			return prMeta.Profile, prof, prMeta.Issue, true
		}
	}

	head := strings.TrimSpace(pr.HeadRefName)
	for _, route := range target.Routes {
		prof, err := worker.Config.ResolveProfile(route.Profile)
		if err != nil {
			continue
		}
		if prof.BranchPrefix != "" && strings.HasPrefix(head, prof.BranchPrefix) {
			return route.Profile, prof, prMeta.Issue, true
		}
	}

	if hasMeta && len(target.Routes) > 0 {
		prof, err := worker.Config.ResolveProfile(target.Routes[0].Profile)
		if err == nil {
			return target.Routes[0].Profile, prof, prMeta.Issue, true
		}
	}
	return "", config.ProfileConfig{}, 0, false
}
