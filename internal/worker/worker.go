package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/agent"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/effective"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/lock"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/notify"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	"github.com/paipaipai666/issue-autosync/internal/sandbox"
	"github.com/paipaipai666/issue-autosync/internal/tasklog"
	"github.com/paipaipai666/issue-autosync/internal/version"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
	"github.com/paipaipai666/issue-autosync/internal/workspace"
)

// releaseLease drops the claim even when the run was cancelled, so a later
// sweep or another host is not blocked until the deadline. A failed release is
// logged rather than returned: the lease expires on its own.
func (worker *Worker) releaseLease(ctx context.Context, dir string, lease workspace.Lease, issueNumber int, logger *logging.Logger) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := worker.Workspace.ReleaseLease(releaseCtx, dir, lease); err != nil {
		logger.Printf("releasing the lease for issue #%d failed, it will expire at %s: %v", issueNumber, lease.Deadline.Format(time.RFC3339), err)
	}
}

// RepoGitHub abstracts repository-scoped GitHub operations for testability.
type RepoGitHub interface {
	ListIssues(ctx context.Context, label string) ([]gh.Issue, error)
	ViewIssue(ctx context.Context, number int) (gh.Issue, error)
	IssueAuthorAssociation(ctx context.Context, number int) (string, error)
	Comments(ctx context.Context, number int) ([]gh.Comment, error)
	EditLabels(ctx context.Context, number int, add, remove []string) error
	EditIssueBody(ctx context.Context, number int, body string) error
	Comment(ctx context.Context, number int, body string) error
	CreateCommentWithID(ctx context.Context, number int, body string) (int64, error)
	UpdateComment(ctx context.Context, commentID int64, body string) error
	FindDraftPR(ctx context.Context, head string) (*gh.PullRequest, error)
	CreateDraftPR(ctx context.Context, base, head, title, body string) (gh.PullRequest, error)
	EditPullRequestBody(ctx context.Context, number int, body string) error
	CheckRuns(ctx context.Context, ref string) ([]gh.CheckRun, error)
	DispatchCheckRun(ctx context.Context, sha, name, conclusion, title, summary string) error
	FailedRunLog(ctx context.Context, branch string, maxLines int) string
	ListOpenPRs(ctx context.Context) ([]gh.PullRequest, error)
	ViewPR(ctx context.Context, number int) (gh.PullRequest, error)
	PRReviews(ctx context.Context, number int) ([]gh.PRReview, error)
	PRReviewComments(ctx context.Context, number int) ([]gh.PRReviewComment, error)
	MarkPRReady(ctx context.Context, number int) error
	MergePR(ctx context.Context, number int, sha, method string) error
}

// WorkspaceController abstracts isolated git worktree operations for testability.
type WorkspaceController interface {
	PrepareWorktree(ctx context.Context, target config.RepoTarget, issueNumber int, branch, upstreamSubmodule, upstreamCommit string) (string, error)
	PreparePRWorktree(ctx context.Context, target config.RepoTarget, prNumber int, branch string) (string, error)
	ResumeWorktree(ctx context.Context, target config.RepoTarget, issueNumber int, branch string) (string, error)
	CleanupWorktree(ctx context.Context, target config.RepoTarget, issueNumber int) error
	CleanupPRWorktree(ctx context.Context, target config.RepoTarget, prNumber int) error
	DiffCheckIn(ctx context.Context, worktreeDir string) (bool, string)
	DiffStatIn(ctx context.Context, worktreeDir, baseBranch string) string
	UpstreamSummaryIn(ctx context.Context, worktreeDir, upstreamSubmodule, baseBranch string) string
	ValidateAndCommitIn(ctx context.Context, worktreeDir, message string, controlFiles, forbiddenPaths []string, maxFileSize int64) (bool, error)
	PushBranchIn(ctx context.Context, worktreeDir, branch string) error
	EnsureBaseRepo(ctx context.Context, target config.RepoTarget) (string, error)
	BaseFile(ctx context.Context, target config.RepoTarget, relPath string) ([]byte, bool, error)
	AcquireLease(ctx context.Context, dir string, issueNumber int, owner string, ttl time.Duration, now time.Time) (workspace.Lease, bool, error)
	PushBranchFenced(ctx context.Context, dir, branch string, lease workspace.Lease) error
	ReleaseLease(ctx context.Context, dir string, lease workspace.Lease) error
}

type Worker struct {
	Config       config.Config
	GH           RepoGitHub
	GHForRepo    func(repo string) RepoGitHub
	Workspace    WorkspaceController
	Agent        agent.Runner
	AgentForName func(name string) (agent.Runner, error)
	VerifyRunner func(ctx context.Context, script string, options execx.Options) (execx.Result, error)
	Notifier     notify.Sender
	Now          func() time.Time
	RunLog       *runlog.Writer
	Live         *runlog.Live
}

func New(cfg config.Config) (*Worker, error) {
	runner, err := agent.New(cfg)
	if err != nil {
		return nil, err
	}
	logger := log.Default()
	baseGH := gh.New(cfg.Repo, cfg.GHCommand, cfg.DryRun, logger)
	var notifier notify.Sender
	if !cfg.DryRun {
		notifier = notify.New(cfg.Notify, logger)
	}
	instance := &Worker{
		Config: cfg,
		GH:     baseGH,
		GHForRepo: func(repo string) RepoGitHub {
			return baseGH.ForRepo(repo)
		},
		Workspace: workspace.New(cfg, logger),
		Agent:     runner,
		AgentForName: func(name string) (agent.Runner, error) {
			return agent.NewForAgent(cfg, name)
		},
		Notifier: notifier,
		Now:      time.Now,
	}
	if strings.TrimSpace(cfg.LogDir) != "" {
		writer, writeErr := runlog.NewWriter(filepath.Join(cfg.LogDir, "runs"), time.Now)
		if writeErr != nil {
			logger.Printf("warning: run history disabled: %v", writeErr)
		} else {
			instance.RunLog = writer
		}
		instance.Live = runlog.NewLive()
	}
	return instance, nil
}

// AcquireHostLock acquires the exclusive host-level lock preventing overlapping worker processes.
func (worker *Worker) AcquireHostLock() (*lock.Guard, bool, error) {
	return worker.acquireRunLock()
}

func (worker *Worker) Run(ctx context.Context) error {
	if worker.Config.DryRun {
		return worker.printDryRun(ctx)
	}

	guard, acquired, err := worker.AcquireHostLock()
	if err != nil {
		return err
	}
	if !acquired {
		log.Printf("another issue-autosync instance is already running; skipping")
		return nil
	}
	defer func() { _ = guard.Release() }()

	return worker.RunSweepUnlocked(ctx)
}

// RunSweepUnlocked runs one poll sweep assuming the caller already holds the host lock.
func (worker *Worker) RunSweepUnlocked(ctx context.Context) error {
	if _, cleanErr := logging.CleanupOldLogs(worker.Config.LogDir, worker.Config.LogRetentionDays, worker.now()); cleanErr != nil {
		log.Printf("warning: cleanup old logs: %v", cleanErr)
	}
	if worker.Config.LogDir != "" {
		if _, cleanErr := runlog.Cleanup(filepath.Join(worker.Config.LogDir, "runs"), worker.Config.Panel.RunRetentionDays, worker.now()); cleanErr != nil {
			log.Printf("warning: cleanup run history: %v", cleanErr)
		}
	}

	repos := worker.Config.EffectiveRepos()
	if len(repos) == 0 {
		return errors.New("no repositories configured")
	}

	var tasks []func() error
	var mergeTasks []func() error
	limitReached := func() bool {
		return worker.Config.MaxIssuesPerRun > 0 && len(tasks) >= worker.Config.MaxIssuesPerRun
	}

	for _, target := range repos {
		if err := worker.recoverStaleRunning(ctx, target); err != nil {
			return err
		}

		ghClient := worker.ghClient(target.Repo)
		for _, route := range target.Routes {
			if limitReached() {
				break
			}
			pending, err := ghClient.ListIssues(ctx, route.Label)
			if err != nil {
				return fmt.Errorf("list pending issues for %s (%s): %w", target.Repo, route.Label, err)
			}
			sortIssuesByNumber(pending)
			for _, issue := range pending {
				if hasAnyWorkflowLabel(issue, target.Labels) {
					continue
				}
				if limitReached() {
					break
				}
				t := target
				r := route
				iss := issue
				tasks = append(tasks, func() error {
					return worker.ProcessTargetIssue(ctx, t, r.Label, r.Profile, iss, false, "")
				})
			}
		}

		if !limitReached() {
			paused, err := ghClient.ListIssues(ctx, target.Labels.NeedsHuman)
			if err != nil {
				return fmt.Errorf("list paused issues for %s: %w", target.Repo, err)
			}
			sortIssuesByNumber(paused)
			for _, issue := range paused {
				if gh.HasLabel(issue, target.Labels.Running) || gh.HasLabel(issue, target.Labels.Done) || gh.HasLabel(issue, target.Labels.Failed) {
					continue
				}
				comments, err := ghClient.Comments(ctx, issue.Number)
				if err != nil {
					return fmt.Errorf("read %s issue #%d comments: %w", target.Repo, issue.Number, err)
				}
				answer, ok := FindDecisionReply(comments)
				if !ok {
					continue
				}
				if limitReached() {
					break
				}
				t := target
				iss := issue
				ans := answer
				prof := worker.resolvePausedProfile(t, iss)
				tasks = append(tasks, func() error {
					return worker.ProcessTargetIssue(ctx, t, "", prof, iss, true, ans)
				})
			}
		}

		openPRs, prErr := ghClient.ListOpenPRs(ctx)
		if prErr != nil {
			log.Printf("warning: list open PRs for %s: %v", target.Repo, prErr)
			continue
		}
		sort.Slice(openPRs, func(i, j int) bool { return openPRs[i].Number < openPRs[j].Number })
		if riskErr := worker.ProcessRiskChecks(ctx, target, openPRs, ghClient); riskErr != nil {
			log.Printf("warning: risk checks for %s: %v", target.Repo, riskErr)
		}
		busyPRs := make(map[int]bool)
		for _, pr := range openPRs {
			if limitReached() {
				break
			}
			if pr.IsCrossRepository {
				continue
			}
			_, prof, _, ok := worker.resolvePRProfile(target, pr)
			if !ok || !prof.ShouldAllowPRFeedback() {
				continue
			}
			_, hasFeedback, fbErr := worker.fetchUnhandledPRFeedback(ctx, ghClient, pr)
			if fbErr != nil {
				log.Printf("warning: check PR #%d feedback for %s: %v", pr.Number, target.Repo, fbErr)
				busyPRs[pr.Number] = true
				continue
			}
			if !hasFeedback {
				continue
			}
			busyPRs[pr.Number] = true
			t := target
			p := pr
			tasks = append(tasks, func() error {
				return worker.ProcessTargetPRFeedback(ctx, t, p)
			})
		}

		if !target.Automerge.Enabled() {
			continue
		}
		mergeCap := target.Automerge.MaxPerRun
		if mergeCap <= 0 {
			mergeCap = 3
		}
		queued := 0
		for _, pr := range openPRs {
			if queued >= mergeCap {
				break
			}
			if busyPRs[pr.Number] || pr.IsCrossRepository {
				continue
			}
			if !gh.PRHasLabel(pr, target.Automerge.RequireLabel) {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(pr.BaseRefName), strings.TrimSpace(target.BaseBranch)) {
				continue
			}
			t := target
			p := pr
			mergeTasks = append(mergeTasks, func() error {
				return worker.ProcessTargetPRMerge(ctx, t, p.Number)
			})
			queued++
		}
	}

	if err := worker.runConcurrentTasks(ctx, tasks); err != nil {
		return err
	}
	return worker.runConcurrentTasks(ctx, mergeTasks)
}

func (worker *Worker) runConcurrentTasks(ctx context.Context, tasks []func() error) error {
	if len(tasks) == 0 {
		return nil
	}
	concurrency := worker.Config.EffectiveMaxConcurrency()
	if concurrency == 1 || len(tasks) == 1 {
		for _, fn := range tasks {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := fn(); err != nil {
				return err
			}
		}
		return nil
	}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	for _, fn := range tasks {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		task := fn
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := task(); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

// DispatchWebhookIssueUnlocked processes a webhook-triggered issue assuming the caller already holds the host lock.
// Unlike RunSingleIssue, unlabeled or closed issues are silently ignored.
func (worker *Worker) DispatchWebhookIssueUnlocked(ctx context.Context, repoName string, issueNumber int) error {
	if issueNumber <= 0 {
		return nil
	}
	target, err := worker.findRepoTarget(repoName)
	if err != nil {
		return err
	}
	ghClient := worker.ghClient(target.Repo)
	issue, err := ghClient.ViewIssue(ctx, issueNumber)
	if err != nil {
		return fmt.Errorf("view %s issue #%d: %w", target.Repo, issueNumber, err)
	}
	if !strings.EqualFold(strings.TrimSpace(issue.State), "open") {
		return nil
	}
	if gh.HasLabel(issue, target.Labels.Running) || gh.HasLabel(issue, target.Labels.Done) || gh.HasLabel(issue, target.Labels.Failed) {
		return nil
	}
	if gh.HasLabel(issue, target.Labels.NeedsHuman) {
		comments, err := ghClient.Comments(ctx, issue.Number)
		if err != nil {
			return fmt.Errorf("read %s issue #%d comments: %w", target.Repo, issue.Number, err)
		}
		reply, ok := FindDecisionReply(comments)
		if !ok {
			return nil
		}
		profileName := worker.resolvePausedProfile(target, issue)
		return worker.ProcessTargetIssue(ctx, target, "", profileName, issue, true, reply)
	}

	for _, route := range target.Routes {
		if gh.HasLabel(issue, route.Label) {
			return worker.ProcessTargetIssue(ctx, target, route.Label, route.Profile, issue, false, "")
		}
	}
	return nil
}

func (worker *Worker) RunSingleIssue(ctx context.Context, repoName string, issueNumber int) error {
	if issueNumber <= 0 {
		return fmt.Errorf("issue number must be positive, got %d", issueNumber)
	}
	target, err := worker.findRepoTarget(repoName)
	if err != nil {
		return err
	}
	ghClient := worker.ghClient(target.Repo)
	issue, err := ghClient.ViewIssue(ctx, issueNumber)
	if err != nil {
		return fmt.Errorf("view %s issue #%d: %w", target.Repo, issueNumber, err)
	}

	resume := false
	answer := ""
	pendingLabel := ""
	profileName := target.Routes[0].Profile

	if gh.HasLabel(issue, target.Labels.NeedsHuman) {
		comments, err := ghClient.Comments(ctx, issue.Number)
		if err != nil {
			return fmt.Errorf("read %s issue #%d comments: %w", target.Repo, issue.Number, err)
		}
		reply, ok := FindDecisionReply(comments)
		if !ok {
			log.Printf("%s issue #%d is waiting for maintainer reply", target.Repo, issue.Number)
			return nil
		}
		resume = true
		answer = reply
		profileName = worker.resolvePausedProfile(target, issue)
	} else {
		for _, route := range target.Routes {
			if gh.HasLabel(issue, route.Label) {
				pendingLabel = route.Label
				profileName = route.Profile
				break
			}
		}
	}

	if worker.Config.DryRun {
		return worker.printIssueDryRun(target, profileName, issue)
	}

	guard, acquired, err := worker.acquireRunLock()
	if err != nil {
		return err
	}
	if !acquired {
		log.Printf("another issue-autosync instance is already running; skipping")
		return nil
	}
	defer func() { _ = guard.Release() }()

	return worker.ProcessTargetIssue(ctx, target, pendingLabel, profileName, issue, resume, answer)
}

func (worker *Worker) ProcessIssue(ctx context.Context, issue gh.Issue, resume bool, answer string) error {
	repos := worker.Config.EffectiveRepos()
	if len(repos) == 0 {
		return errors.New("no repositories configured")
	}
	target := repos[0]
	pendingLabel := target.Labels.Pending
	profileName := target.Routes[0].Profile
	if resume {
		pendingLabel = ""
		profileName = worker.resolvePausedProfile(target, issue)
	}
	return worker.ProcessTargetIssue(ctx, target, pendingLabel, profileName, issue, resume, answer)
}

func (worker *Worker) ProcessTargetIssue(ctx context.Context, target config.RepoTarget, pendingLabel, profileName string, issue gh.Issue, resume bool, answer string) error {
	logger, err := logging.NewForRepo(worker.logDir(), target.Repo, issue.Number)
	if err != nil {
		return err
	}
	defer logger.Close()

	ghClient := worker.ghClient(target.Repo)
	profile, err := worker.Config.ResolveProfile(profileName)
	if err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, pendingLabel, profileName, nil, "任务配置无效。", err, logger)
	}

	allowed, denyReason, authErr := worker.authorizeIssue(ctx, ghClient, issue, profile)
	if authErr != nil {
		return worker.failTarget(ctx, target, ghClient, issue, pendingLabel, profileName, nil, "校验 Issue 作者权限失败。", authErr, logger)
	}
	if !allowed {
		logger.Printf("skipping %s issue #%d: %s", target.Repo, issue.Number, denyReason)
		worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf("未满足自动化触发权限要求，已跳过处理。\n\n%s", denyReason), logger)
		remove := []string{target.Labels.Running}
		if pendingLabel != "" {
			remove = append(remove, pendingLabel)
		}
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Failed}, remove, logger)
		return nil
	}

	meta, branch, doneEarly, err := worker.prepareTaskMetadata(ctx, target, ghClient, profile, profileName, issue, pendingLabel, logger)
	if err != nil {
		return err
	}
	if doneEarly {
		return nil
	}

	risk := taskRisk(issue, meta)
	logger.Printf("%s issue #%d risk: %s", target.Repo, issue.Number, risk)
	if risk == version.LevelMajor && profile.ShouldAllowMajor() && !workflow.HasApproval(profile.Nodes) {
		logger.Printf("%s issue #%d is risk: major and profile %q allows an unattended start; the draft pull request is the approval gate", target.Repo, issue.Number, profileName)
	}
	if risk == version.LevelMajor && !workflow.HasApproval(profile.Nodes) && !profile.ShouldAllowMajor() {
		gateMode := worker.Config.EffectiveGateMode()
		if gateMode.Blocks() {
			return worker.failTarget(ctx, target, ghClient, issue, pendingLabel, profileName, nil,
				"重大变更需要人工审批，已在启动前停止。",
				fmt.Errorf("risk: major needs a workflow with an approval node; profile %q has none", profileName), logger)
		}
		if gateMode.Observes() {
			logger.Printf("gate observe: %s issue #%d is risk: major but profile %q has no approval node", target.Repo, issue.Number, profileName)
			worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf(
				"Gate observe: this task is `risk: major` but profile `%s` declares no approval node; with `AUTOSYNC_GATES=enforce` it would have been refused before the agent started.",
				profileName), logger)
		}
	}

	leaseDir, err := worker.Workspace.EnsureBaseRepo(ctx, target)
	if err != nil {
		return fmt.Errorf("preparing the base repository for %s failed: %w", target.Repo, err)
	}
	lease, acquired, err := worker.Workspace.AcquireLease(ctx, leaseDir, issue.Number, worker.Config.WorkerID, worker.Config.LeaseTTL, worker.now())
	if err != nil {
		return fmt.Errorf("acquiring the lease for %s issue #%d failed: %w", target.Repo, issue.Number, err)
	}
	if !acquired {
		logger.Printf("%s issue #%d is leased by %s until %s; skipping", target.Repo, issue.Number, lease.Owner, lease.Deadline.Format(time.RFC3339))
		return nil
	}
	defer worker.releaseLease(ctx, leaseDir, lease, issue.Number, logger)

	if !resume {
		claimed, claimErr := worker.claimTarget(ctx, ghClient, target.Labels, pendingLabel, issue.Number, logger)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			logger.Printf("%s issue #%d is already claimed or no longer pending", target.Repo, issue.Number)
			return nil
		}
	} else {
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Running}, []string{target.Labels.NeedsHuman}, logger)
	}

	run := worker.startRun(target, issue, profileName, string(risk), branch, logger.Path(), logger)
	defer run.Finish()

	var progress *progressTracker
	if worker.Config.ShouldPostProgress() {
		stageNames := buildProgressStages(profile)
		progress = newProgressTracker(ghClient, target.Repo, issue.Number, profileName, branch, stageNames, logger, worker.now)
		progress.Start(ctx)
	}

	meta.Profile = profileName
	meta.Branch = branch
	meta.StartedAt = worker.now().UTC().Format(time.RFC3339)
	updatedBody := metadata.UpsertIssueMetadata(issue.Body, meta)
	if err := ghClient.EditIssueBody(ctx, issue.Number, updatedBody); err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "保存任务状态失败。", err, logger)
	}
	issue.Body = updatedBody

	var wtDir string
	if resume {
		logger.Printf("resuming %s issue #%d (%s) on branch %s", target.Repo, issue.Number, profileName, branch)
		wtDir, err = worker.Workspace.ResumeWorktree(ctx, target, issue.Number, branch)
		if err != nil {
			return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "恢复工作区失败。", err, logger)
		}
	} else {
		logger.Printf("starting %s issue #%d (%s) on branch %s", target.Repo, issue.Number, profileName, branch)
		wtDir, err = worker.Workspace.PrepareWorktree(ctx, target, issue.Number, branch, profile.UpstreamSubmodule, meta.Commit)
		if err != nil {
			return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "准备工作区失败。", err, logger)
		}
	}

	if target.AllowInRepoConfig {
		inRepo, found, cfgErr := worker.loadInRepoConfig(ctx, target, wtDir, logger)
		if cfgErr != nil {
			return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "仓库内配置文件格式或安全校验失败。", cfgErr, logger)
		}
		if found {
			logger.Printf("applying in-repo config overrides for profile %s", profileName)
			profile = config.MergeInRepoProfile(profile, inRepo, profileName)
		}
	}

	if profile.Mode != config.ProfileModeInvestigate && len(profile.VerifyCommands) == 0 && !workflow.HasEvidenceRun(profile.Nodes) {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress,
			"该任务配置没有 verify_commands，无法在没有任何验证的情况下标记完成。",
			fmt.Errorf("profile %q has no verify_commands and no evidence run in its nodes; configure one in .github/issue-autosync.jsonc or AUTOSYNC_VERIFY_COMMANDS", profileName), logger)
	}

	decisionFile := worker.decisionFileName()
	decisionPath := filepath.Join(wtDir, decisionFile)
	if err := os.Remove(decisionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "清理旧决策文件失败。", err, logger)
	}
	reportPath := filepath.Join(wtDir, ".dsh-report.md")
	_ = os.Remove(reportPath)

	agentEnv := worker.prepareAgentEnv()
	implTimeout, reviewTimeout, taskLogTimeout := worker.resolveTimeouts(profile)

	if err := worker.ensureProfileDeps(ctx, wtDir, profile, agentEnv, implTimeout, logger); err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "准备项目依赖失败。", err, logger)
	}
	if err := worker.runShellCommands(ctx, wtDir, "setup", profile.SetupCommands, agentEnv, implTimeout, logger); err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "执行初始化命令失败。", err, logger)
	}
	if len(profile.VerifyCommands) > 0 {
		logger.Printf("running baseline verification commands before the automated workflow")
		if _, baselineErr := worker.runVerifyGate(ctx, wtDir, profile.VerifyCommands, agentEnv, reviewTimeout, logger); baselineErr != nil {
			return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "基线验证未通过：干净的工作树无法通过 verify_commands。", baselineErr, logger)
		}
	}

	var notes []prompt.MaintainerNote
	if profile.Mode != config.ProfileModeVersionSync {
		notes = worker.collectMaintainerNotes(ctx, ghClient, issue.Number, resume, answer, logger)
	}

	runner, err := worker.agentRunner(profile.Agent)
	if err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "初始化 Agent 失败。", err, logger)
	}

	promptOpts := prompt.TaskPromptOptions{
		Mode:               profile.Mode,
		Repo:               target.Repo,
		BaseBranch:         target.BaseBranch,
		IssueNumber:        issue.Number,
		IssueTitle:         issue.Title,
		IssueBody:          metadata.StripIssueMetadata(issue.Body),
		MaintainerNotes:    notes,
		Current:            meta.Current,
		Latest:             meta.Latest,
		Commit:             meta.Commit,
		UpstreamSubmodule:  profile.UpstreamSubmodule,
		ReadFiles:          profile.ReadFiles,
		Instructions:       profile.Instructions,
		ReviewInstructions: profile.ReviewInstructions,
		VerifyCommands:     profile.VerifyCommands,
		ForbiddenPaths:     profile.ForbiddenPaths,
		DecisionFile:       decisionFile,
		ReportFile:         ".dsh-report.md",
		Answers:            answer,
		Agent:              runner.Name(),
	}

	runtimeNode := &nodeRunner{
		worker: worker, runner: runner, target: target, ghClient: ghClient, issue: issue,
		profileName: profileName, profile: profile, opts: promptOpts, wtDir: wtDir,
		agentEnv: agentEnv, decisionPath: decisionPath, implTimeout: implTimeout,
		reviewTimeout: reviewTimeout, taskLogTimeout: taskLogTimeout, progress: progress,
		logger: logger, meta: &meta, answer: answer, runID: run.ID(),
		taskReport: func() (tasklog.Report, error) {
			return tasklog.Aggregate(filepath.Join(worker.Config.LogDir, "task-logs"), 20)
		},
	}
	nodes := effective.Nodes(profile)
	executor := workflow.NewExecutor(nodes, runtimeNode)
	if resume {
		executor.ResumeSession = meta.Session
	}
	execResult, execErr := executor.Run(ctx)
	if execErr != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "自动化流程执行失败。", execErr, logger)
	}
	if execResult.Paused {
		run.Done(runlog.StatusNeedsHuman, execResult.Pending)
		meta.Pending = execResult.Pending
		body := metadata.UpsertIssueMetadata(issue.Body, meta)
		if err := ghClient.EditIssueBody(ctx, issue.Number, body); err != nil {
			logger.Printf("warning: record pause checkpoint for %s issue #%d: %v", target.Repo, issue.Number, err)
		} else {
			issue.Body = body
			logger.Printf("paused at %s", execResult.Pending)
		}
		return nil
	}
	if meta.Pending != "" {
		meta.Pending = ""
		if body := metadata.UpsertIssueMetadata(issue.Body, meta); body != issue.Body {
			if err := ghClient.EditIssueBody(ctx, issue.Number, body); err != nil {
				logger.Printf("warning: clear pause checkpoint for %s issue #%d: %v", target.Repo, issue.Number, err)
			} else {
				issue.Body = body
			}
		}
	}
	evidence := make([]prompt.VerificationRecord, 0, len(execResult.Evidence))
	for _, item := range execResult.Evidence {
		evidence = append(evidence, prompt.VerificationRecord{Command: item.Command, ExitCode: item.ExitCode, Output: item.Output})
	}
	promptOpts.Verification = evidence

	if profileOutcome(profile) == workflow.OutcomeReport {
		progress.Advance(ctx, "发布排查结论")
		reportBytes, readErr := os.ReadFile(reportPath)
		if readErr != nil || strings.TrimSpace(string(reportBytes)) == "" {
			if readErr == nil {
				readErr = errors.New("report file .dsh-report.md is empty")
			}
			return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "调查任务未生成报告文件 (.dsh-report.md)。", readErr, logger)
		}
		worker.comment(ctx, ghClient, issue.Number, "## 🔍 自动排查结论\n\n"+strings.TrimSpace(string(reportBytes)), logger)
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Done}, []string{target.Labels.Running}, logger)
		progress.Finish(ctx, "done", "已发布排查结论")
		run.Done(runlog.StatusDone, "")
		if cleanupErr := worker.Workspace.CleanupWorktree(ctx, target, issue.Number); cleanupErr != nil {
			logger.Printf("warning: cleanup worktree for %s issue #%d: %v", target.Repo, issue.Number, cleanupErr)
		}
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventDone,
			Repo:        target.Repo,
			IssueNumber: issue.Number,
			IssueTitle:  issue.Title,
			IssueURL:    issue.URL,
			Profile:     profileName,
			Message:     "Investigation report posted.",
			Timestamp:   worker.now().UTC(),
		}, logger)
		return nil
	}

	if diffOK, diffOutput := worker.Workspace.DiffCheckIn(ctx, wtDir); !diffOK {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "工作区存在空白字符或冲突标记问题。", errors.New(diffOutput), logger)
	}

	if profileOutcome(profile) == workflow.OutcomeNone {
		worker.comment(ctx, ghClient, issue.Number, "自动流程已完成，按 workflow 的 `outcome: none` 不创建 PR。", logger)
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Done}, []string{target.Labels.Running}, logger)
		progress.Finish(ctx, "done", "流程完成，未创建 PR")
		run.Done(runlog.StatusDone, "")
		_ = worker.Workspace.CleanupWorktree(ctx, target, issue.Number)
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventDone,
			Repo:        target.Repo,
			IssueNumber: issue.Number,
			IssueTitle:  issue.Title,
			IssueURL:    issue.URL,
			Profile:     profileName,
			Message:     "Workflow finished without a pull request.",
			Timestamp:   worker.now().UTC(),
		}, logger)
		return nil
	}

	progress.Advance(ctx, "提交并创建草稿 PR")
	controlFiles := []string{decisionFile, ".dsh-task-log.md", ".dsh-report.md"}
	changed, err := worker.Workspace.ValidateAndCommitIn(ctx, wtDir, fmt.Sprintf("chore: apply automated changes for issue #%d", issue.Number), controlFiles, profile.ForbiddenPaths, profile.MaxFileSizeBytes)
	if err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "校验或提交任务结果失败。", err, logger)
	}
	if !changed {
		worker.comment(ctx, ghClient, issue.Number, "Agent 完成，但没有产生任何修改。", logger)
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Done}, []string{target.Labels.Running}, logger)
		progress.Finish(ctx, "done", "未产生文件变更")
		run.Done(runlog.StatusDone, "")
		_ = worker.Workspace.CleanupWorktree(ctx, target, issue.Number)
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventDone,
			Repo:        target.Repo,
			IssueNumber: issue.Number,
			IssueTitle:  issue.Title,
			IssueURL:    issue.URL,
			Profile:     profileName,
			Message:     "Completed with no repository changes.",
			Timestamp:   worker.now().UTC(),
		}, logger)
		return nil
	}

	if err := worker.Workspace.PushBranchFenced(ctx, wtDir, branch, lease); err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "推送分支失败。", err, logger)
	}

	// The draft PR is created before the CI wait: the pull_request event is what
	// starts the repository's workflows for an auto/* branch, so polling first
	// would wait for checks that nothing has triggered.
	pr, err := worker.ensureTargetDraftPR(ctx, target, ghClient, issue, meta, profile, wtDir, branch, evidence, logger)
	if err != nil {
		return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "创建草稿 PR 失败。", err, logger)
	}
	if pr.URL != "" {
		worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf("已创建草稿 PR: %s", pr.URL), logger)
	}

	ciState := ""
	if profile.ShouldPollCI() {
		progress.Advance(ctx, "远端检查")
		conclusion, failureLog := worker.waitForCI(ctx, ghClient, branch, logger)
		evidence = append(evidence, remoteCheckRecord(branch, conclusion, failureLog))
		if conclusion == "failure" {
			logger.Printf("remote checks failed for %s issue #%d, running one repair round", target.Repo, issue.Number)
			progress.Advance(ctx, "远端检查")
			promptOpts.CIFailure = failureLog
			repairPrompt := prompt.BuildCIRepair(promptOpts)
			repairResult, repairErr := runner.Run(ctx, repairPrompt, "", execx.Options{
				Dir:     wtDir,
				Env:     agentEnv,
				Timeout: reviewTimeout,
				Stream:  logger.Writer(),
			})
			logAgentTails("ci-repair", repairResult, logger)
			if repairErr != nil {
				return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "远端检查修复执行失败。", repairErr, logger)
			}
			if paused, pauseErr := worker.handleDecisionIfPresent(ctx, target, ghClient, issue, profileName, progress, decisionPath, logger); pauseErr != nil {
				return pauseErr
			} else if paused {
				run.Done(runlog.StatusNeedsHuman, "")
				return nil
			}
			if repairResult.ExitCode != 0 {
				return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "远端检查修复没有成功完成。", fmt.Errorf("exit code %d", repairResult.ExitCode), logger)
			}
			if len(profile.VerifyCommands) > 0 {
				records, gateErr := worker.runVerifyGate(ctx, wtDir, profile.VerifyCommands, agentEnv, reviewTimeout, logger)
				evidence = append(evidence, records...)
				if gateErr != nil {
					return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "远端检查修复后验证门禁未通过。", gateErr, logger)
				}
			}
			changed, commitErr := worker.Workspace.ValidateAndCommitIn(ctx, wtDir, fmt.Sprintf("fix: repair remote checks for issue #%d", issue.Number), controlFiles, profile.ForbiddenPaths, profile.MaxFileSizeBytes)
			if commitErr != nil {
				return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "提交远端检查修复失败。", commitErr, logger)
			}
			if !changed {
				logger.Printf("remote check repair produced no changes for %s issue #%d", target.Repo, issue.Number)
			} else if pushErr := worker.Workspace.PushBranchFenced(ctx, wtDir, branch, lease); pushErr != nil {
				return worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "推送远端检查修复失败。", pushErr, logger)
			}
			conclusion, failureLog = worker.waitForCI(ctx, ghClient, branch, logger)
			evidence = append(evidence, remoteCheckRecord(branch+" (after repair)", conclusion, failureLog))
			ciState = conclusion
		} else {
			ciState = conclusion
		}
		if pr.Number > 0 {
			body := worker.renderIssuePRBody(ctx, target, issue, meta, profile, wtDir, branch, evidence)
			if bodyErr := ghClient.EditPullRequestBody(ctx, pr.Number, body); bodyErr != nil {
				logger.Printf("warning: rewrite the body of PR #%d after the CI wait: %v", pr.Number, bodyErr)
			}
		}
	}

	if ciState != "" && ciState != "success" && ciState != "unknown" {
		worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf("草稿 PR 已创建，但远端检查结果为 %s。请人工确认后再合并。", ciState), logger)
		worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.NeedsHuman}, []string{target.Labels.Running, target.Labels.Done}, logger)
		progress.Finish(ctx, "needs-human", fmt.Sprintf("远端检查结果 %s，需要人工确认", ciState))
		run.Done(runlog.StatusNeedsHuman, "")
		if cleanupErr := worker.Workspace.CleanupWorktree(ctx, target, issue.Number); cleanupErr != nil {
			logger.Printf("warning: cleanup worktree for %s issue #%d: %v", target.Repo, issue.Number, cleanupErr)
		}
		return nil
	}
	worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Done}, []string{target.Labels.Running}, logger)
	progress.Finish(ctx, "done", fmt.Sprintf("已创建草稿 PR: %s", pr.URL))
	run.Done(runlog.StatusDone, "")
	if cleanupErr := worker.Workspace.CleanupWorktree(ctx, target, issue.Number); cleanupErr != nil {
		logger.Printf("warning: cleanup worktree for %s issue #%d: %v", target.Repo, issue.Number, cleanupErr)
	}
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventDone,
		Repo:        target.Repo,
		IssueNumber: issue.Number,
		IssueTitle:  issue.Title,
		IssueURL:    issue.URL,
		PRURL:       pr.URL,
		Profile:     profileName,
		Message:     "Draft pull request created.",
		Timestamp:   worker.now().UTC(),
	}, logger)
	return nil
}

func (worker *Worker) recoverStaleRunning(ctx context.Context, target config.RepoTarget) error {
	if worker.Config.StaleRunningTimeout <= 0 {
		return nil
	}
	ghClient := worker.ghClient(target.Repo)
	running, err := ghClient.ListIssues(ctx, target.Labels.Running)
	if err != nil {
		return fmt.Errorf("list running issues for %s: %w", target.Repo, err)
	}
	for _, issue := range running {
		meta, found, parseErr := metadata.ParseOptionalTaskState(issue.Body)
		if parseErr != nil || !found || meta.StartedAt == "" {
			continue
		}
		startedAt, timeErr := time.Parse(time.RFC3339, meta.StartedAt)
		if timeErr != nil {
			continue
		}
		if worker.now().Sub(startedAt) < worker.Config.StaleRunningTimeout {
			continue
		}
		log.Printf("recovering stale running issue %s #%d (startedAt=%s)", target.Repo, issue.Number, meta.StartedAt)
		_ = ghClient.Comment(ctx, issue.Number, fmt.Sprintf("检测到任务在 `%s` 状态停留超过 %s（开始于 %s），已自动回收状态并清理临时工作区。", target.Labels.Running, worker.Config.StaleRunningTimeout, meta.StartedAt))
		_ = ghClient.EditLabels(ctx, issue.Number, []string{target.Labels.Failed}, []string{target.Labels.Running, target.Labels.NeedsHuman})
		if worker.Workspace != nil {
			_ = worker.Workspace.CleanupWorktree(ctx, target, issue.Number)
		}
		worker.emitNotification(ctx, notify.Event{
			Type:        notify.EventStaleRecovered,
			Repo:        target.Repo,
			IssueNumber: issue.Number,
			IssueTitle:  issue.Title,
			IssueURL:    issue.URL,
			Profile:     meta.Profile,
			Message:     fmt.Sprintf("Recovered stale running issue (started at %s).", meta.StartedAt),
			Timestamp:   worker.now().UTC(),
		}, nil)
	}
	return nil
}

func (worker *Worker) authorizeIssue(ctx context.Context, ghClient RepoGitHub, issue gh.Issue, profile config.ProfileConfig) (bool, string, error) {
	if len(profile.AllowedAuthors) > 0 {
		matched := false
		for _, allowed := range profile.AllowedAuthors {
			if strings.EqualFold(strings.TrimSpace(allowed), strings.TrimSpace(issue.Author.Login)) && issue.Author.Login != "" {
				matched = true
				break
			}
		}
		if !matched {
			return false, fmt.Sprintf("author @%s is not in allowed_authors", issue.Author.Login), nil
		}
	}
	if len(profile.RequireAuthorAssociation) > 0 {
		assoc, err := ghClient.IssueAuthorAssociation(ctx, issue.Number)
		if err != nil {
			return false, "", err
		}
		matched := false
		for _, allowed := range profile.RequireAuthorAssociation {
			if strings.EqualFold(strings.TrimSpace(allowed), strings.TrimSpace(assoc)) {
				matched = true
				break
			}
		}
		if !matched {
			return false, fmt.Sprintf("author_association %q is not permitted", assoc), nil
		}
	}
	return true, "", nil
}

func (worker *Worker) prepareTaskMetadata(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, profile config.ProfileConfig, profileName string, issue gh.Issue, pendingLabel string, logger *logging.Logger) (metadata.IssueMetadata, string, bool, error) {
	if profile.Mode == config.ProfileModeVersionSync {
		meta, err := metadata.ParseIssueMetadata(issue.Body)
		if err != nil {
			worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf("无法读取任务信息，任务失败。\n\n`%s`", err.Error()), logger)
			remove := []string{target.Labels.Running, target.Labels.NeedsHuman}
			if pendingLabel != "" {
				remove = append(remove, pendingLabel)
			}
			worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Failed}, remove, logger)
			worker.emitNotification(ctx, notify.Event{
				Type:        notify.EventFailed,
				Repo:        target.Repo,
				IssueNumber: issue.Number,
				IssueTitle:  issue.Title,
				IssueURL:    issue.URL,
				Profile:     profileName,
				Message:     "无法读取任务信息: " + err.Error(),
				Timestamp:   worker.now().UTC(),
			}, logger)
			return metadata.IssueMetadata{}, "", true, nil
		}
		comparison, compareErr := version.Compare(meta.Latest, meta.Current)
		if compareErr != nil {
			return metadata.IssueMetadata{}, "", true, worker.failTarget(ctx, target, ghClient, issue, pendingLabel, profileName, nil, "版本号无法比较。", compareErr, logger)
		}
		if comparison <= 0 {
			worker.comment(ctx, ghClient, issue.Number, fmt.Sprintf("任务目标版本已经是 %s，无需更新。", meta.Current), logger)
			remove := []string{target.Labels.Running}
			if pendingLabel != "" {
				remove = append(remove, pendingLabel)
			}
			worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.Done}, remove, logger)
			return metadata.IssueMetadata{}, "", true, nil
		}
		branch := meta.Branch
		if branch == "" {
			branch = profile.BranchPrefix + version.Normalize(meta.Latest)
		}
		return meta, branch, false, nil
	}

	meta, _, err := metadata.ParseOptionalTaskState(issue.Body)
	if err != nil {
		return metadata.IssueMetadata{}, "", true, worker.failTarget(ctx, target, ghClient, issue, pendingLabel, profileName, nil, "任务元数据格式错误。", err, logger)
	}
	branch := meta.Branch
	if branch == "" {
		branch = fmt.Sprintf("%s%d", profile.BranchPrefix, issue.Number)
	}
	return meta, branch, false, nil
}

func (worker *Worker) claimTarget(ctx context.Context, ghClient RepoGitHub, labels config.Labels, pendingLabel string, number int, logger *logging.Logger) (bool, error) {
	current, err := ghClient.ViewIssue(ctx, number)
	if err != nil {
		return false, err
	}
	if gh.HasLabel(current, labels.Running) || gh.HasLabel(current, labels.Done) || gh.HasLabel(current, labels.Failed) || gh.HasLabel(current, labels.NeedsHuman) {
		return false, nil
	}
	if pendingLabel != "" && !gh.HasLabel(current, pendingLabel) {
		return false, nil
	}
	logger.Printf("claiming issue #%d", number)
	var remove []string
	if pendingLabel != "" {
		remove = append(remove, pendingLabel)
	}
	if err := ghClient.EditLabels(ctx, number, []string{labels.Running}, remove); err != nil {
		return false, err
	}
	return true, nil
}

// loadInRepoConfig reads the in-repo config from the base branch.
//
// It deliberately never reads the worktree: a task that can relax the gate that
// judges it has no gate. A copy that exists only in the worktree is ignored and
// logged, so the contributor sees why it did not apply.
func (worker *Worker) loadInRepoConfig(ctx context.Context, target config.RepoTarget, wtDir string, logger *logging.Logger) (config.InRepoConfig, bool, error) {
	for _, rel := range config.InRepoConfigCandidates() {
		data, found, err := worker.Workspace.BaseFile(ctx, target, rel)
		if err != nil {
			return config.InRepoConfig{}, true, fmt.Errorf("read %s from %s: %w", rel, target.BaseBranch, err)
		}
		if !found {
			continue
		}
		parsed, err := config.ParseInRepoConfig(data)
		if err != nil {
			return config.InRepoConfig{}, true, fmt.Errorf("parse %s: %w", rel, err)
		}
		return parsed, true, nil
	}
	if rel := worktreeInRepoConfig(wtDir); rel != "" && logger != nil {
		logger.Printf("ignoring %s: in-repo config is read from %s, never from the worktree", rel, target.BaseBranch)
	}
	return config.InRepoConfig{}, false, nil
}

func worktreeInRepoConfig(wtDir string) string {
	if strings.TrimSpace(wtDir) == "" {
		return ""
	}
	for _, rel := range config.InRepoConfigCandidates() {
		if _, err := os.Stat(filepath.Join(wtDir, rel)); err == nil {
			return rel
		}
	}
	return ""
}

func (worker *Worker) handleDecisionIfPresent(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, issue gh.Issue, profileName string, progress *progressTracker, decisionPath string, logger *logging.Logger) (bool, error) {
	decision, ok, decisionErr := readDecision(decisionPath)
	if decisionErr != nil {
		return false, worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "决策文件无法解析。", decisionErr, logger)
	}
	if !ok {
		return false, nil
	}
	body, renderErr := metadata.RenderDecisionComment(decision)
	if renderErr != nil {
		return false, worker.failTarget(ctx, target, ghClient, issue, "", profileName, progress, "决策文件格式不正确。", renderErr, logger)
	}
	worker.comment(ctx, ghClient, issue.Number, body+"\n\n<!-- dsh-decision -->", logger)
	worker.labels(ctx, ghClient, issue.Number, []string{target.Labels.NeedsHuman}, []string{target.Labels.Running}, logger)
	progress.Finish(ctx, "waiting", "等待维护者决策回复")
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventNeedsHuman,
		Repo:        target.Repo,
		IssueNumber: issue.Number,
		IssueTitle:  issue.Title,
		IssueURL:    issue.URL,
		Profile:     profileName,
		Message:     fmt.Sprintf("Waiting for maintainer decision: %s", decision.Questions[0].Question),
		Timestamp:   worker.now().UTC(),
	}, logger)
	return true, nil
}

func buildProgressStages(profile config.ProfileConfig) []string {
	if profile.Mode == config.ProfileModeInvestigate {
		return []string{"准备隔离工作区", "执行自动化任务", "发布排查结论"}
	}
	stages := []string{"准备隔离工作区", "执行自动化任务"}
	if profile.ShouldRunReview() {
		stages = append(stages, "独立代码审查")
	}
	if len(profile.VerifyCommands) > 0 {
		stages = append(stages, "确定性验证门禁")
	}
	stages = append(stages, "提交并创建草稿 PR")
	if profile.ShouldPollCI() {
		stages = append(stages, "远端检查")
	}
	return stages
}

func (worker *Worker) ensureProfileDeps(ctx context.Context, wtDir string, profile config.ProfileConfig, env []string, timeout time.Duration, logger *logging.Logger) error {
	if profile.Mode != config.ProfileModeVersionSync || len(profile.SetupCommands) > 0 {
		return nil
	}
	lockPath := filepath.Join(wtDir, "pnpm-lock.yaml")
	if _, err := os.Stat(lockPath); err != nil {
		return nil
	}
	nodeModules := filepath.Join(wtDir, "node_modules")
	if _, err := os.Stat(nodeModules); err == nil {
		return nil
	}
	logger.Printf("detected pnpm-lock.yaml without node_modules; installing dependencies into worktree")
	cmd := "pnpm install --frozen-lockfile --ignore-scripts --prefer-offline || pnpm install --frozen-lockfile --ignore-scripts"
	if _, err := worker.runShell(ctx, cmd, execx.Options{
		Dir:     wtDir,
		Env:     env,
		Timeout: timeout,
		Stream:  logger.Writer(),
	}); err != nil {
		return fmt.Errorf("auto pnpm install: %w", err)
	}
	return nil
}

func (worker *Worker) runShellCommands(ctx context.Context, dir, stage string, commands []string, env []string, timeout time.Duration, logger *logging.Logger) error {
	for _, cmd := range commands {
		trimmed := strings.TrimSpace(cmd)
		if trimmed == "" {
			continue
		}
		logger.Printf("running %s command: %s", stage, trimmed)
		if _, err := worker.runShell(ctx, trimmed, execx.Options{
			Dir:     dir,
			Env:     env,
			Timeout: timeout,
			Stream:  logger.Writer(),
		}); err != nil {
			return fmt.Errorf("%s command %q: %w", stage, trimmed, err)
		}
	}
	return nil
}

// runVerifyGate runs every verify command and keeps the observed result of each,
// so the review pass and the pull request body can show what actually ran.
func (worker *Worker) runVerifyGate(ctx context.Context, dir string, commands []string, env []string, timeout time.Duration, logger *logging.Logger) ([]prompt.VerificationRecord, error) {
	records := make([]prompt.VerificationRecord, 0, len(commands))
	var failures []string
	for _, cmd := range commands {
		trimmed := strings.TrimSpace(cmd)
		if trimmed == "" {
			continue
		}
		logger.Printf("running verify command: %s", trimmed)
		result, err := worker.runShell(ctx, trimmed, execx.Options{
			Dir:     dir,
			Env:     env,
			Timeout: timeout,
			Stream:  logger.Writer(),
		})
		output := strings.TrimSpace(result.Stdout)
		if output == "" {
			output = strings.TrimSpace(result.Stderr)
		}
		records = append(records, prompt.VerificationRecord{Command: trimmed, ExitCode: result.ExitCode, Output: output})
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v\n%s", trimmed, err, execx.Tail(output, 40)))
		}
	}
	if len(failures) > 0 {
		return records, errors.New(strings.Join(failures, "\n"))
	}
	return records, nil
}

// treeDigest captures the working tree state so a review that edited files can be
// told apart from one that only read them.
func (worker *Worker) treeDigest(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var parts []string
	for _, args := range [][]string{
		{"status", "--porcelain=v1", "--untracked-files=all"},
		{"diff", "--binary"},
	} {
		result, err := execx.RunOK(ctx, worker.Config.GitCommand, args, execx.Options{Dir: dir})
		if err != nil {
			continue
		}
		parts = append(parts, result.Stdout)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// waitForCI polls the checks attached to a branch and returns a short conclusion
// plus the failed workflow log, so the caller can decide whether to repair.
func (worker *Worker) waitForCI(ctx context.Context, ghClient RepoGitHub, ref string, logger *logging.Logger) (string, string) {
	timeout := worker.Config.CIWaitTimeout
	interval := worker.Config.CIPollInterval
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	if interval <= 0 {
		interval = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	grace := worker.Config.CINoChecksGrace
	if grace < 0 {
		grace = 0
	}
	started := time.Now()
	for {
		checks, err := ghClient.CheckRuns(ctx, ref)
		if err != nil {
			logger.Printf("warning: read checks for %s: %v", ref, err)
		} else if len(checks) == 0 {
			if time.Since(started) >= grace {
				logger.Printf("no check runs appeared for %s within %s; nothing to verify remotely", ref, grace)
				return "unknown", ""
			}
		} else {
			pending := false
			failed := ""
			for _, check := range checks {
				if check.Status != "completed" {
					pending = true
					continue
				}
				switch check.Conclusion {
				case "success", "neutral", "skipped":
				default:
					if failed == "" {
						failed = check.Name
					}
				}
			}
			if !pending {
				if failed == "" {
					return "success", ""
				}
				logger.Printf("remote check failed for %s: %s", ref, failed)
				return "failure", ghClient.FailedRunLog(ctx, ref, 80)
			}
		}
		if time.Now().After(deadline) {
			logger.Printf("warning: remote checks for %s did not settle within %s", ref, timeout)
			return "timeout", ""
		}
		select {
		case <-ctx.Done():
			return "timeout", ""
		case <-time.After(interval):
		}
	}
}

func conclusionExitCode(conclusion string) int {
	if conclusion == "success" {
		return 0
	}
	return 1
}

func (worker *Worker) collectMaintainerNotes(ctx context.Context, ghClient RepoGitHub, issueNumber int, resume bool, decisionAnswer string, logger *logging.Logger) []prompt.MaintainerNote {
	comments, err := ghClient.Comments(ctx, issueNumber)
	if err != nil {
		logger.Printf("warning: failed to read comments for issue #%d: %v", issueNumber, err)
		return nil
	}
	var notes []prompt.MaintainerNote
	for _, c := range comments {
		if metadata.IsWorkerComment(c.Body) || strings.Contains(c.Body, "<!-- dsh-decision -->") {
			continue
		}
		if c.AuthorAssociation != "OWNER" && c.AuthorAssociation != "MEMBER" && c.AuthorAssociation != "COLLABORATOR" {
			continue
		}
		trimmed := strings.TrimSpace(c.Body)
		if trimmed == "" {
			continue
		}
		if resume && trimmed == strings.TrimSpace(decisionAnswer) {
			continue
		}
		notes = append(notes, prompt.MaintainerNote{
			Author: c.User.Login,
			Body:   trimmed,
		})
	}
	return notes
}

func (worker *Worker) saveTaskLog(issueNumber int, logger *logging.Logger) error {
	return worker.saveTaskLogFromDir(worker.Config.Workspace, "", issueNumber, logger)
}

func (worker *Worker) saveTaskLogFromDir(workDir, repo string, issueNumber int, logger *logging.Logger) error {
	source := filepath.Join(workDir, ".dsh-task-log.md")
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
	base := fmt.Sprintf("%s-issue-%d", worker.now().Format("2006-01-02"), issueNumber)
	if strings.TrimSpace(repo) != "" {
		slug := strings.ReplaceAll(strings.TrimSpace(repo), "/", "-")
		base = fmt.Sprintf("%s-%s-issue-%d", worker.now().Format("2006-01-02"), slug, issueNumber)
	}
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

func (worker *Worker) ensureTargetDraftPR(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, issue gh.Issue, meta metadata.IssueMetadata, profile config.ProfileConfig, wtDir, branch string, evidence []prompt.VerificationRecord, logger *logging.Logger) (gh.PullRequest, error) {
	existing, err := ghClient.FindDraftPR(ctx, branch)
	if err != nil {
		return gh.PullRequest{}, err
	}
	if existing != nil {
		worker.applyAutomergeLabel(ctx, target, ghClient, issue, existing.Number, logger)
		return *existing, nil
	}
	title := worker.pullRequestTitle(issue, profile)
	pr, err := ghClient.CreateDraftPR(ctx, target.BaseBranch, branch, title, worker.renderIssuePRBody(ctx, target, issue, meta, profile, wtDir, branch, evidence))
	if err != nil {
		return gh.PullRequest{}, err
	}
	worker.applyAutomergeLabel(ctx, target, ghClient, issue, pr.Number, logger)
	return pr, nil
}

// applyAutomergeLabel carries the issue-level opt-in to the pull request. The
// merge pipeline still requires the label, so removing it here or on the issue
// stops the merge.
func (worker *Worker) applyAutomergeLabel(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, issue gh.Issue, prNumber int, logger *logging.Logger) {
	policy := target.Automerge
	if !policy.Enabled() || policy.RequireLabel == "" || !gh.HasLabel(issue, policy.RequireLabel) {
		return
	}
	worker.labels(ctx, ghClient, prNumber, []string{policy.RequireLabel}, nil, logger)
}

// remoteCheckRecord turns a CI conclusion into an evidence row. "unknown" means
// no workflow ran for the branch at all, so there is nothing to report as a pass.
func remoteCheckRecord(branch, conclusion, failureLog string) prompt.VerificationRecord {
	output := strings.TrimSpace(conclusion + "\n" + failureLog)
	exitCode := conclusionExitCode(conclusion)
	if conclusion == "unknown" {
		exitCode = 0
		output = strings.TrimSpace("no check runs appeared; nothing to verify remotely\n" + failureLog)
	}
	return prompt.VerificationRecord{
		Command:  fmt.Sprintf("GitHub Actions checks on %s", branch),
		ExitCode: exitCode,
		Output:   output,
	}
}

func (worker *Worker) pullRequestTitle(issue gh.Issue, profile config.ProfileConfig) string {
	title := fmt.Sprintf("Automated task for issue #%d", issue.Number)
	if profile.Mode != config.ProfileModeVersionSync && strings.TrimSpace(issue.Title) != "" {
		title = fmt.Sprintf("Fix #%d: %s", issue.Number, strings.TrimSpace(issue.Title))
	}
	return title
}

func (worker *Worker) renderIssuePRBody(ctx context.Context, target config.RepoTarget, issue gh.Issue, meta metadata.IssueMetadata, profile config.ProfileConfig, wtDir, branch string, evidence []prompt.VerificationRecord) string {
	var body strings.Builder
	fmt.Fprintf(&body, "Automated task for issue #%d.\n\n", issue.Number)
	if profile.ShouldCloseIssueOnMerge() {
		fmt.Fprintf(&body, "Closes #%d\n\n", issue.Number)
	} else {
		fmt.Fprintf(&body, "Refs #%d\n\n", issue.Number)
	}
	if profile.Mode == config.ProfileModeVersionSync {
		fmt.Fprintf(&body, "- Current: `%s`\n- Latest: `%s`\n- Upstream commit: `%s`\n", meta.Current, meta.Latest, meta.Commit)
	}
	if strings.TrimSpace(issue.URL) != "" {
		fmt.Fprintf(&body, "- Issue: %s\n", issue.URL)
	}
	risk := taskRisk(issue, meta)
	fmt.Fprintf(&body, "- Risk: %s\n", risk)
	currentChannel := version.ChannelOf(meta.Current)
	targetChannel := version.ChannelOf(meta.Latest)
	if parsed, ok := version.ParseChannel(meta.Channel); ok {
		targetChannel = parsed
	}
	if currentChannel != version.ChannelStable || targetChannel != version.ChannelStable {
		fmt.Fprintf(&body, "- Channel: %s -> %s\n", currentChannel, targetChannel)
	}
	if len(evidence) > 0 {
		body.WriteString("\n" + prompt.RenderVerificationMarkdown(evidence, 25))
	} else if len(profile.VerifyCommands) > 0 {
		body.WriteString("\n- Verification: no command ran\n")
	}
	if profile.Mode == config.ProfileModeVersionSync && profile.UpstreamSubmodule != "" {
		if summary := worker.Workspace.UpstreamSummaryIn(ctx, wtDir, profile.UpstreamSubmodule, target.BaseBranch); summary != "" {
			fmt.Fprintf(&body, "\n### Upstream commits\n\n```\n%s\n```\n", summary)
		}
	}
	if findings := readFindings(filepath.Join(worker.Config.LogDir, "findings"), issue.Number); findings != "" {
		body.WriteString("\n### Review findings\n\n" + findings + "\n")
	}
	if stat := worker.Workspace.DiffStatIn(ctx, wtDir, target.BaseBranch); stat != "" {
		fmt.Fprintf(&body, "\n### Diff summary\n\n```\n%s\n```\n", stat)
	}
	body.WriteString("\nThis PR was created as a draft by issue-autosync. Review and merge manually unless this repository has the automerge pipeline enabled.")
	body.WriteString("\n\n" + metadata.RenderPRMetadata(metadata.PRMetadata{
		Issue:           issue.Number,
		Profile:         meta.Profile,
		Branch:          branch,
		Risk:            risk.String(),
		Channel:         targetChannel.String(),
		PreviousChannel: currentChannel.String(),
	}))

	return body.String()
}

func (worker *Worker) failTarget(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, issue gh.Issue, pendingLabel, profileName string, progress *progressTracker, message string, cause error, logger *logging.Logger) error {
	logger.Printf("%s issue #%d failed: %v", target.Repo, issue.Number, cause)
	detail := strings.TrimSpace(cause.Error())
	if detail == "" {
		detail = "unknown error"
	}

	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	progress.Finish(cleanupCtx, "failed", message)
	worker.comment(cleanupCtx, ghClient, issue.Number, fmt.Sprintf("%s\n\n```\n%s\n```", message, execx.Tail(detail, 40)), logger)
	remove := []string{target.Labels.Running, target.Labels.NeedsHuman}
	if pendingLabel != "" {
		remove = append(remove, pendingLabel)
	}
	worker.labels(cleanupCtx, ghClient, issue.Number, []string{target.Labels.Failed}, remove, logger)
	if worker.Workspace != nil {
		if cleanupErr := worker.Workspace.CleanupWorktree(cleanupCtx, target, issue.Number); cleanupErr != nil {
			logger.Printf("warning: cleanup worktree on failure for %s issue #%d: %v", target.Repo, issue.Number, cleanupErr)
		}
	}
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventFailed,
		Repo:        target.Repo,
		IssueNumber: issue.Number,
		IssueTitle:  issue.Title,
		IssueURL:    issue.URL,
		Profile:     profileName,
		Message:     fmt.Sprintf("%s %s", message, execx.Tail(detail, 10)),
		Timestamp:   worker.now().UTC(),
	}, logger)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (worker *Worker) emitNotification(ctx context.Context, event notify.Event, logger *logging.Logger) {
	if worker.Notifier == nil {
		return
	}
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := worker.Notifier.Notify(notifyCtx, event); err != nil {
		if logger != nil {
			logger.Printf("warning: send %s notification for %s#%d: %v", event.Type, event.Repo, event.IssueNumber, err)
		} else {
			log.Printf("warning: send %s notification for %s#%d: %v", event.Type, event.Repo, event.IssueNumber, err)
		}
	}
}

func (worker *Worker) comment(ctx context.Context, ghClient RepoGitHub, number int, body string, logger *logging.Logger) {
	if err := ghClient.Comment(ctx, number, body); err != nil {
		logger.Printf("comment issue #%d failed: %v", number, err)
	}
}

func (worker *Worker) labels(ctx context.Context, ghClient RepoGitHub, number int, add, remove []string, logger *logging.Logger) {
	if err := ghClient.EditLabels(ctx, number, add, remove); err != nil {
		logger.Printf("edit labels for issue #%d failed: %v", number, err)
	}
}

func (worker *Worker) printDryRun(ctx context.Context) error {
	repos := worker.Config.EffectiveRepos()
	if len(repos) == 0 {
		fmt.Println("no repositories configured")
		return nil
	}
	total := 0
	for _, target := range repos {
		ghClient := worker.ghClient(target.Repo)
		for _, route := range target.Routes {
			issues, err := ghClient.ListIssues(ctx, route.Label)
			if err != nil {
				return err
			}
			sortIssuesByNumber(issues)
			for _, issue := range issues {
				if hasAnyWorkflowLabel(issue, target.Labels) {
					continue
				}
				total++
				if err := worker.printIssueDryRun(target, route.Profile, issue); err != nil {
					fmt.Printf("%s issue #%d error: %v\n", target.Repo, issue.Number, err)
				}
			}
		}
	}
	if total == 0 {
		fmt.Println("no pending issue tasks")
	}
	return nil
}

func (worker *Worker) printIssueDryRun(target config.RepoTarget, profileName string, issue gh.Issue) error {
	profile, err := worker.Config.ResolveProfile(profileName)
	if err != nil {
		return err
	}
	opts := prompt.TaskPromptOptions{
		Mode:               profile.Mode,
		Repo:               target.Repo,
		BaseBranch:         target.BaseBranch,
		IssueNumber:        issue.Number,
		IssueTitle:         issue.Title,
		IssueBody:          metadata.StripIssueMetadata(issue.Body),
		UpstreamSubmodule:  profile.UpstreamSubmodule,
		ReadFiles:          profile.ReadFiles,
		Instructions:       profile.Instructions,
		ReviewInstructions: profile.ReviewInstructions,
		VerifyCommands:     profile.VerifyCommands,
		ForbiddenPaths:     profile.ForbiddenPaths,
		DecisionFile:       worker.decisionFileName(),
	}
	var branch string
	if profile.Mode == config.ProfileModeVersionSync {
		meta, metaErr := metadata.ParseIssueMetadata(issue.Body)
		if metaErr != nil {
			return metaErr
		}
		opts.Current = meta.Current
		opts.Latest = meta.Latest
		opts.Commit = meta.Commit
		branch = profile.BranchPrefix + version.Normalize(meta.Latest)
		fmt.Printf("[%s] issue #%d (%s): %s -> %s (%s)\n", target.Repo, issue.Number, profileName, meta.Current, meta.Latest, meta.Commit)
	} else {
		branch = fmt.Sprintf("%s%d", profile.BranchPrefix, issue.Number)
		fmt.Printf("[%s] issue #%d (%s): %s\n", target.Repo, issue.Number, profileName, issue.Title)
	}
	fmt.Printf("branch: %s\n\n", branch)
	fmt.Println(prompt.BuildInitial(opts))
	return nil
}

func (worker *Worker) ghClient(repo string) RepoGitHub {
	if worker.GHForRepo != nil {
		return worker.GHForRepo(repo)
	}
	return worker.GH
}

func (worker *Worker) agentRunner(profileAgent string) (agent.Runner, error) {
	if strings.TrimSpace(profileAgent) == "" && worker.Agent != nil {
		return worker.Agent, nil
	}
	if worker.AgentForName != nil {
		name := strings.TrimSpace(profileAgent)
		if name == "" {
			name = worker.Config.Agent
		}
		return worker.AgentForName(name)
	}
	if worker.Agent != nil {
		return worker.Agent, nil
	}
	return nil, errors.New("no agent runner configured")
}

func (worker *Worker) runShell(ctx context.Context, script string, options execx.Options) (execx.Result, error) {
	if worker.VerifyRunner != nil {
		return worker.VerifyRunner(ctx, script, options)
	}
	shellCmd, shellArgs := execx.ShellCommand(script)
	cmdName, cmdArgs, err := sandbox.Wrap(worker.Config, options.Dir, shellCmd, shellArgs)
	if err != nil {
		return execx.Result{}, err
	}
	return execx.RunOK(ctx, cmdName, cmdArgs, options)
}

func (worker *Worker) findRepoTarget(repoName string) (config.RepoTarget, error) {
	repos := worker.Config.EffectiveRepos()
	if len(repos) == 0 {
		return config.RepoTarget{}, errors.New("no repositories configured")
	}
	trimmed := strings.TrimSpace(repoName)
	if trimmed == "" {
		if len(repos) == 1 {
			return repos[0], nil
		}
		return config.RepoTarget{}, errors.New("--repo is required when multiple repositories are configured")
	}
	for _, r := range repos {
		if strings.EqualFold(r.Repo, trimmed) {
			return r, nil
		}
	}
	return config.RepoTarget{}, fmt.Errorf("repository %q is not configured", trimmed)
}

func (worker *Worker) resolvePausedProfile(target config.RepoTarget, issue gh.Issue) string {
	if meta, found, err := metadata.ParseOptionalTaskState(issue.Body); err == nil && found && meta.Profile != "" {
		return meta.Profile
	}
	if len(target.Routes) > 0 {
		return target.Routes[0].Profile
	}
	return "general"
}

func (worker *Worker) resolveTimeouts(profile config.ProfileConfig) (implTimeout, reviewTimeout, taskLogTimeout time.Duration) {
	implTimeout = profile.ImplTimeout
	if implTimeout <= 0 {
		implTimeout = worker.Config.ImplTimeout
	}
	if implTimeout <= 0 {
		implTimeout = worker.Config.DSHTimeout
	}
	if implTimeout <= 0 {
		implTimeout = 2 * time.Hour
	}

	reviewTimeout = profile.ReviewTimeout
	if reviewTimeout <= 0 {
		reviewTimeout = worker.Config.ReviewTimeout
	}
	if reviewTimeout <= 0 {
		reviewTimeout = 30 * time.Minute
	}

	taskLogTimeout = worker.Config.TaskLogTimeout
	if taskLogTimeout <= 0 {
		taskLogTimeout = 10 * time.Minute
	}
	return implTimeout, reviewTimeout, taskLogTimeout
}

func (worker *Worker) acquireRunLock() (*lock.Guard, bool, error) {
	lockPath := filepath.Join(worker.logDir(), "issue-autosync.lock")
	guard, err := lock.Acquire(lockPath)
	if errors.Is(err, lock.ErrLocked) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("acquire lock %s: %w", lockPath, err)
	}
	return guard, true, nil
}

func (worker *Worker) prepareAgentEnv() []string {
	emptyGH := filepath.Join(worker.logDir(), "empty-gh-config")
	_ = os.MkdirAll(emptyGH, 0o700)
	return config.SanitizeAgentEnv(os.Environ(), emptyGH, worker.Config.EnvStrip)
}

func (worker *Worker) logDir() string {
	if strings.TrimSpace(worker.Config.LogDir) != "" {
		return worker.Config.LogDir
	}
	return os.TempDir()
}

func (worker *Worker) decisionFileName() string {
	if strings.TrimSpace(worker.Config.DecisionFile) != "" {
		return worker.Config.DecisionFile
	}
	return ".dsh-decision.json"
}

func (worker *Worker) now() time.Time {
	if worker.Now != nil {
		return worker.Now()
	}
	return time.Now()
}

func sortIssuesByNumber(issues []gh.Issue) {
	sort.Slice(issues, func(left, right int) bool {
		return issues[left].Number < issues[right].Number
	})
}

func hasAnyWorkflowLabel(issue gh.Issue, labels config.Labels) bool {
	return gh.HasLabel(issue, labels.Running) ||
		gh.HasLabel(issue, labels.Done) ||
		gh.HasLabel(issue, labels.Failed) ||
		gh.HasLabel(issue, labels.NeedsHuman)
}

func logAgentTails(stage string, result execx.Result, logger *logging.Logger) {
	if result.Stdout != "" {
		logger.Printf("%s stdout tail:\n%s", stage, execx.Tail(result.Stdout, 120))
	}
	if result.Stderr != "" {
		logger.Printf("%s stderr tail:\n%s", stage, execx.Tail(result.Stderr, 120))
	}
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

// FindDecisionReply finds the latest maintainer reply posted after the last dsh-decision comment.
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
