package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/logging"
	"github.com/paipaipai666/issue-autosync/internal/merge"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/notify"
	"github.com/paipaipai666/issue-autosync/internal/prompt"
	"github.com/paipaipai666/issue-autosync/internal/version"
)

const (
	mergeLabelBlocked = "auto-merge-blocked"
	mergeLabelMerged  = "auto-merged"

	mergeVerdictApproved        = "approved"
	mergeVerdictBlockedGates    = "blocked-gates"
	mergeVerdictBlockedFindings = "blocked-findings"
	mergeVerdictMerged          = "merged"
)

// errMergeHeadMoved means the branch changed between reading the pull request
// and checking it out. No verdict is recorded for a tree nobody reviewed.
var errMergeHeadMoved = errors.New("pull request head moved before review")

func (worker *Worker) DispatchWebhookPRMergeUnlocked(ctx context.Context, repoName string, prNumber int) error {
	if prNumber <= 0 {
		return nil
	}
	target, err := worker.findRepoTarget(repoName)
	if err != nil {
		return err
	}
	return worker.ProcessTargetPRMerge(ctx, target, prNumber)
}

// ProcessTargetPRMerge decides whether one pull request may be merged, reviews
// it with an agent when the deterministic gates pass, and merges only while the
// reviewed head commit is still current.
func (worker *Worker) ProcessTargetPRMerge(ctx context.Context, target config.RepoTarget, prNumber int) error {
	policy := target.Automerge
	if !policy.Enabled() {
		return nil
	}
	ghClient := worker.ghClient(target.Repo)
	pr, err := ghClient.ViewPR(ctx, prNumber)
	if err != nil {
		return fmt.Errorf("view %s PR #%d: %w", target.Repo, prNumber, err)
	}
	if !strings.EqualFold(strings.TrimSpace(pr.State), "open") || pr.IsCrossRepository {
		return nil
	}
	// The label is the human opt-in. A queued event can race with its removal;
	// leaving silently is better than posting a block comment for a PR the
	// maintainer just took out of the pipeline.
	if !gh.PRHasLabel(pr, policy.RequireLabel) {
		return nil
	}
	// A maintainer comment or review that the feedback loop has not handled yet
	// outranks an automatic merge. The feedback run may push a new head, which
	// would invalidate any review this run could produce.
	if _, hasFeedback, feedbackErr := worker.fetchUnhandledPRFeedback(ctx, ghClient, pr); feedbackErr == nil && hasFeedback {
		return nil
	}

	logger, err := logging.NewForRepo(worker.logDir(), target.Repo+"-merge", pr.Number)
	if err != nil {
		return err
	}
	defer logger.Close()

	meta, hasMeta := metadata.ParsePRMetadata(pr.Body)
	if hasMeta && meta.Issue > 0 {
		if issue, issueErr := ghClient.ViewIssue(ctx, meta.Issue); issueErr == nil && gh.HasLabel(issue, target.Labels.Running) {
			logger.Printf("skipping PR #%d: linked issue #%d is still running", pr.Number, meta.Issue)
			return nil
		}
	}

	comments, err := ghClient.Comments(ctx, pr.Number)
	if err != nil {
		return fmt.Errorf("read %s PR #%d comments: %w", target.Repo, pr.Number, err)
	}
	verdict, _ := mergeVerdict(comments, pr.HeadRefOID)
	switch verdict {
	case mergeVerdictMerged:
		return nil
	case mergeVerdictBlockedFindings:
		logger.Printf("PR #%d already has blocking findings for head %s", pr.Number, shortSHA(pr.HeadRefOID))
		return nil
	}

	profileName, profile, owned := worker.mergeProfile(target, pr)
	snapshot, err := worker.mergeSnapshot(ctx, target, ghClient, pr, owned)
	if err != nil {
		return err
	}
	decision := merge.Evaluate(mergePolicy(policy), snapshot)
	if decision.Blocked() {
		if verdict == mergeVerdictBlockedGates {
			logger.Printf("PR #%d head %s is still blocked: %s", pr.Number, shortSHA(pr.HeadRefOID), strings.Join(decision.Reasons, "; "))
			return nil
		}
		return worker.blockMerge(ctx, target, ghClient, pr, decision.Reasons, nil, logger)
	}

	logger.Printf("PR #%d head %s passed deterministic gates (profile=%s)", pr.Number, shortSHA(pr.HeadRefOID), profileName)
	if verdict == mergeVerdictApproved {
		if !policy.Enforcing() {
			return nil
		}
		return worker.finishMerge(ctx, target, ghClient, pr, profileName, nil, logger)
	}

	var findings []prompt.Finding
	if policy.Review {
		findings, retryReasons, reviewErr := worker.reviewMergePR(ctx, target, ghClient, pr, meta, profile, logger)
		if reviewErr != nil {
			if errors.Is(reviewErr, errMergeHeadMoved) {
				logger.Printf("PR #%d skipped: %v", pr.Number, reviewErr)
				return nil
			}
			return worker.blockMerge(ctx, target, ghClient, pr, []string{"merge review failed: " + reviewErr.Error()}, nil, logger)
		}
		if len(retryReasons) > 0 {
			return worker.blockMerge(ctx, target, ghClient, pr, retryReasons, nil, logger)
		}
		blocking := blockingFindings(findings)
		if len(blocking) > 0 {
			reasons := make([]string, 0, len(blocking))
			for _, finding := range blocking {
				reasons = append(reasons, fmt.Sprintf("%s: %s", finding.Severity, finding.Claim))
			}
			return worker.blockMerge(ctx, target, ghClient, pr, reasons, findings, logger)
		}
		logger.Printf("PR #%d head %s passed the merge review", pr.Number, shortSHA(pr.HeadRefOID))
	}

	return worker.finishMerge(ctx, target, ghClient, pr, profileName, findings, logger)
}

func (worker *Worker) mergeProfile(target config.RepoTarget, pr gh.PullRequest) (string, config.ProfileConfig, bool) {
	profileName, profile, _, ok := worker.resolvePRProfile(target, pr)
	if !ok {
		return "", config.ProfileConfig{}, false
	}
	return profileName, profile, true
}

func mergePolicy(cfg config.AutomergeConfig) merge.Policy {
	return merge.Policy{
		MaxRisk:            version.Level(cfg.MaxRisk),
		RequireLabel:       cfg.RequireLabel,
		MaxFiles:           cfg.MaxFiles,
		MaxLines:           cfg.MaxLines,
		ForbiddenPaths:     cfg.ForbiddenPaths,
		AllowedChannels:    cfg.AllowedChannels,
		AllowChannelChange: cfg.AllowChannelChange,
	}
}

func (worker *Worker) mergeSnapshot(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, pr gh.PullRequest, owned bool) (merge.Snapshot, error) {
	var checks []gh.CheckRun
	if strings.TrimSpace(pr.HeadRefOID) != "" {
		listed, err := ghClient.CheckRuns(ctx, pr.HeadRefOID)
		if err != nil {
			return merge.Snapshot{}, fmt.Errorf("read %s PR #%d checks: %w", target.Repo, pr.Number, err)
		}
		checks = listed
	}
	labels := make([]string, 0, len(pr.Labels))
	for _, label := range pr.Labels {
		labels = append(labels, label.Name)
	}
	files := make([]merge.File, 0, len(pr.Files))
	for _, file := range pr.Files {
		files = append(files, merge.File{Path: file.Path, Additions: file.Additions, Deletions: file.Deletions})
	}
	risk := version.LevelPatch
	if parsed, ok := metadata.ParsePRRisk(pr.Body); ok {
		risk = parsed
	}
	channel := version.ChannelStable
	previousChannel := version.ChannelStable
	if prMeta, ok := metadata.ParsePRMetadata(pr.Body); ok {
		if prMeta.Channel != "" {
			channel = version.Channel(prMeta.Channel)
		}
		if prMeta.PreviousChannel != "" {
			previousChannel = version.Channel(prMeta.PreviousChannel)
		}
	}
	checkList := make([]merge.Check, 0, len(checks))
	for _, check := range checks {
		checkList = append(checkList, merge.Check{Name: check.Name, Status: check.Status, Conclusion: check.Conclusion})
	}
	return merge.Snapshot{
		State:            pr.State,
		IsDraft:          pr.IsDraft,
		CrossRepository:  pr.IsCrossRepository,
		WorkerOwned:      owned,
		BaseRefName:      pr.BaseRefName,
		BaseBranch:       target.BaseBranch,
		HeadSHA:          pr.HeadRefOID,
		Risk:             risk,
		Channel:          channel,
		PreviousChannel:  previousChannel,
		Labels:           labels,
		ReviewDecision:   pr.ReviewDecision,
		Mergeable:        pr.Mergeable,
		MergeStateStatus: pr.MergeStateStatus,
		Checks:           checkList,
		ChangedFiles:     pr.ChangedFiles,
		Files:            files,
	}, nil
}

// reviewMergePR re-runs the deterministic gate on the reviewed commit and asks
// one agent to audit the committed diff. A reviewer that edits the tree fails
// the review, and unreadable findings count as no review at all.
func (worker *Worker) reviewMergePR(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, pr gh.PullRequest, meta metadata.PRMetadata, profile config.ProfileConfig, logger *logging.Logger) ([]prompt.Finding, []string, error) {
	wtDir, err := worker.Workspace.PreparePRWorktree(ctx, target, pr.Number, pr.HeadRefName)
	if err != nil {
		return nil, nil, fmt.Errorf("prepare PR worktree: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 30*time.Second)
		defer cancel()
		_ = worker.Workspace.CleanupPRWorktree(cleanupCtx, target, pr.Number)
	}()

	head, err := worker.worktreeHead(ctx, wtDir)
	if err != nil {
		return nil, []string{"cannot read the checked out commit: " + err.Error()}, nil
	}
	if strings.TrimSpace(pr.HeadRefOID) != "" && !strings.EqualFold(head, pr.HeadRefOID) {
		return nil, nil, fmt.Errorf("%w: reviewed %s, checked out %s", errMergeHeadMoved, shortSHA(pr.HeadRefOID), shortSHA(head))
	}

	agentEnv := worker.prepareAgentEnv()
	implTimeout, reviewTimeout, _ := worker.resolveTimeouts(profile)
	if err := worker.ensureProfileDeps(ctx, wtDir, profile, agentEnv, implTimeout, logger); err != nil {
		return nil, []string{"prepare project dependencies failed: " + err.Error()}, nil
	}
	if err := worker.runShellCommands(ctx, wtDir, "setup", profile.SetupCommands, agentEnv, implTimeout, logger); err != nil {
		return nil, []string{"setup command failed: " + err.Error()}, nil
	}

	var evidence []prompt.VerificationRecord
	if target.Automerge.Recheck && len(profile.VerifyCommands) > 0 {
		records, verifyErr := worker.runVerifyGate(ctx, wtDir, profile.VerifyCommands, agentEnv, reviewTimeout, logger)
		evidence = records
		if verifyErr != nil {
			return nil, []string{"deterministic gate failed:\n" + execx.Tail(verifyErr.Error(), 40)}, nil
		}
	}

	reviewAgent := strings.TrimSpace(target.Automerge.ReviewAgent)
	if reviewAgent == "" {
		reviewAgent = profile.Agent
	}
	runner, err := worker.agentRunner(reviewAgent)
	if err != nil {
		return nil, []string{"no agent runner: " + err.Error()}, nil
	}

	opts := prompt.TaskPromptOptions{
		Repo:               target.Repo,
		BaseBranch:         target.BaseBranch,
		IssueNumber:        meta.Issue,
		PRNumber:           pr.Number,
		PRTitle:            pr.Title,
		PRBody:             pr.Body,
		HeadSHA:            pr.HeadRefOID,
		ReadFiles:          profile.ReadFiles,
		ReviewInstructions: profile.ReviewInstructions,
		Verification:       evidence,
	}
	if meta.Issue > 0 {
		if issue, issueErr := ghClient.ViewIssue(ctx, meta.Issue); issueErr == nil {
			opts.IssueTitle = issue.Title
			opts.IssueBody = metadata.StripIssueMetadata(issue.Body)
		}
	}

	before := worker.treeDigest(wtDir)
	result, runErr := runner.Run(ctx, prompt.BuildMergeReview(opts), "", execx.Options{
		Dir:     wtDir,
		Env:     agentEnv,
		Timeout: reviewTimeout,
		Stream:  logger.Writer(),
	})
	logAgentTails("merge-review", result, logger)
	if runErr != nil {
		return nil, []string{"merge review agent failed: " + runErr.Error()}, nil
	}
	if result.ExitCode != 0 {
		return nil, []string{fmt.Sprintf("merge review agent exited %d", result.ExitCode)}, nil
	}
	if after := worker.treeDigest(wtDir); after != before {
		return nil, []string{"merge reviewer changed the working tree; reviewers report findings instead of editing"}, nil
	}
	findings, found := prompt.ParseFindingsOutput(result.Stdout)
	if !found {
		return nil, []string{"merge reviewer printed no readable findings; a review the worker cannot read did not happen"}, nil
	}
	logger.Printf("merge review for PR #%d head %s reported %d finding(s)", pr.Number, shortSHA(pr.HeadRefOID), len(findings))
	return findings, nil, nil
}

// finishMerge re-reads mutable GitHub state, marks a draft ready only when the
// mode can merge, and records the verdict. It never uses --admin.
func (worker *Worker) finishMerge(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, pr gh.PullRequest, profileName string, findings []prompt.Finding, logger *logging.Logger) error {
	policy := target.Automerge
	reviewedSHA := pr.HeadRefOID
	if policy.Enforcing() && pr.IsDraft {
		if err := ghClient.MarkPRReady(ctx, pr.Number); err != nil {
			return worker.blockMerge(ctx, target, ghClient, pr, []string{"marking the pull request ready failed: " + err.Error()}, nil, logger)
		}
	}

	fresh, err := ghClient.ViewPR(ctx, pr.Number)
	if err != nil {
		return fmt.Errorf("re-read %s PR #%d: %w", target.Repo, pr.Number, err)
	}
	if !strings.EqualFold(strings.TrimSpace(fresh.State), "open") {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(fresh.HeadRefOID), strings.TrimSpace(reviewedSHA)) {
		logger.Printf("PR #%d head moved from %s to %s; the next sweep re-reviews", pr.Number, shortSHA(reviewedSHA), shortSHA(fresh.HeadRefOID))
		return nil
	}
	if !gh.PRHasLabel(fresh, policy.RequireLabel) {
		return worker.blockMerge(ctx, target, ghClient, fresh, []string{fmt.Sprintf("the %q label was removed before merge", policy.RequireLabel)}, nil, logger)
	}

	snapshot, err := worker.mergeSnapshot(ctx, target, ghClient, fresh, true)
	if err != nil {
		return err
	}
	if decision := merge.Evaluate(mergePolicy(policy), snapshot); decision.Blocked() {
		return worker.blockMerge(ctx, target, ghClient, fresh, decision.Reasons, nil, logger)
	}

	if !policy.Enforcing() {
		worker.comment(ctx, ghClient, pr.Number, fmt.Sprintf(
			"## 自动合并观察\n\nHead `%s` 已通过确定性门禁和独立审查。`mode=observe`，因此没有合并。\n\n%s",
			shortSHA(reviewedSHA), mergeMarker(reviewedSHA, mergeVerdictApproved)), logger)
		logger.Printf("observe mode: PR #%d head %s would be merged", pr.Number, shortSHA(reviewedSHA))
		return nil
	}

	mergeErr := ghClient.MergePR(ctx, pr.Number, reviewedSHA, policy.MergeMethod)
	// A lost response can hide a merge that actually happened. Re-read before
	// treating an error as a failed merge; posting a block comment on a merged PR
	// is worse than one extra API call.
	merged, viewErr := ghClient.ViewPR(ctx, pr.Number)
	wasMerged := viewErr == nil && (strings.TrimSpace(merged.MergedAt) != "" || strings.EqualFold(merged.State, "MERGED"))
	if !wasMerged {
		if mergeErr != nil {
			return worker.blockMerge(ctx, target, ghClient, fresh, []string{"merge command failed: " + mergeErr.Error()}, nil, logger)
		}
		return worker.blockMerge(ctx, target, ghClient, fresh, []string{"GitHub did not report the pull request as merged"}, nil, logger)
	}

	var body strings.Builder
	fmt.Fprintf(&body, "## 已自动合并\n\nHead `%s` 通过了确定性门禁和独立审查。\n\n", shortSHA(reviewedSHA))
	if len(findings) > 0 {
		body.WriteString("### 低优先级审查发现\n\n")
		body.WriteString(prompt.RenderFindings(findings))
		body.WriteString("\n\n")
	}
	body.WriteString(mergeMarker(reviewedSHA, mergeVerdictMerged))
	worker.comment(ctx, ghClient, pr.Number, body.String(), logger)
	worker.labels(ctx, ghClient, pr.Number, []string{mergeLabelMerged}, []string{mergeLabelBlocked}, logger)
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventDone,
		Repo:        target.Repo,
		IssueNumber: pr.Number,
		IssueTitle:  pr.Title,
		IssueURL:    pr.URL,
		PRURL:       pr.URL,
		Profile:     profileName,
		Message:     fmt.Sprintf("Automatically merged PR #%d at %s.", pr.Number, shortSHA(reviewedSHA)),
		Timestamp:   worker.now().UTC(),
	}, logger)
	logger.Printf("merged %s PR #%d at head %s", target.Repo, pr.Number, shortSHA(reviewedSHA))
	return nil
}

func (worker *Worker) blockMerge(ctx context.Context, target config.RepoTarget, ghClient RepoGitHub, pr gh.PullRequest, reasons []string, findings []prompt.Finding, logger *logging.Logger) error {
	verdict := mergeVerdictBlockedGates
	if len(findings) > 0 {
		verdict = mergeVerdictBlockedFindings
	}
	comments, err := ghClient.Comments(ctx, pr.Number)
	if err == nil {
		if existing, ok := mergeVerdict(comments, pr.HeadRefOID); ok && existing == verdict {
			logger.Printf("PR #%d already recorded %s for head %s", pr.Number, verdict, shortSHA(pr.HeadRefOID))
			worker.labels(ctx, ghClient, pr.Number, []string{mergeLabelBlocked}, nil, logger)
			return nil
		}
	}

	var body strings.Builder
	fmt.Fprintf(&body, "## 自动合并审查未通过\n\nHead: `%s`\n\n", pr.HeadRefOID)
	body.WriteString(merge.RenderReasons(reasons))
	if len(findings) > 0 {
		body.WriteString("\n\n### 审查发现\n\n")
		body.WriteString(prompt.RenderFindings(findings))
	}
	fmt.Fprintf(&body, "\n\n修复后 push 新 commit 会自动重新审查；也可以移除 `%s` label 停止自动合并。\n\n", target.Automerge.RequireLabel)
	body.WriteString(mergeMarker(pr.HeadRefOID, verdict))
	worker.comment(ctx, ghClient, pr.Number, body.String(), logger)
	worker.labels(ctx, ghClient, pr.Number, []string{mergeLabelBlocked}, nil, logger)
	worker.emitNotification(ctx, notify.Event{
		Type:        notify.EventNeedsHuman,
		Repo:        target.Repo,
		IssueNumber: pr.Number,
		IssueTitle:  pr.Title,
		IssueURL:    pr.URL,
		PRURL:       pr.URL,
		Message:     fmt.Sprintf("PR #%d is blocked from auto-merge: %s", pr.Number, strings.Join(reasons, "; ")),
		Timestamp:   worker.now().UTC(),
	}, logger)
	logger.Printf("PR #%d head %s blocked from auto-merge: %s", pr.Number, shortSHA(pr.HeadRefOID), strings.Join(reasons, "; "))
	return nil
}

func (worker *Worker) worktreeHead(ctx context.Context, dir string) (string, error) {
	gitCmd := strings.TrimSpace(worker.Config.GitCommand)
	if gitCmd == "" {
		gitCmd = "git"
	}
	result, err := execx.RunOK(ctx, gitCmd, []string{"rev-parse", "HEAD"}, execx.Options{Dir: dir})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Stdout), nil
}

func blockingFindings(findings []prompt.Finding) []prompt.Finding {
	var blocking []prompt.Finding
	for _, finding := range findings {
		switch strings.ToLower(strings.TrimSpace(finding.Severity)) {
		case "low":
			continue
		default:
			blocking = append(blocking, finding)
		}
	}
	return blocking
}

func mergeMarker(sha, verdict string) string {
	return fmt.Sprintf("<!-- dsh-merge sha=%s verdict=%s -->", strings.TrimSpace(sha), verdict)
}

// mergeVerdict returns the latest verdict recorded for this exact head commit.
// A new commit makes every older verdict irrelevant.
func mergeVerdict(comments []gh.Comment, sha string) (string, bool) {
	trimmedSHA := strings.TrimSpace(sha)
	if trimmedSHA == "" {
		return "", false
	}
	prefix := "<!-- dsh-merge sha=" + trimmedSHA + " verdict="
	verdict := ""
	for _, comment := range comments {
		index := strings.Index(comment.Body, prefix)
		if index < 0 {
			continue
		}
		rest := comment.Body[index+len(prefix):]
		end := strings.Index(rest, " -->")
		if end < 0 {
			continue
		}
		verdict = strings.TrimSpace(rest[:end])
	}
	return verdict, verdict != ""
}

func shortSHA(sha string) string {
	trimmed := strings.TrimSpace(sha)
	if len(trimmed) > 12 {
		return trimmed[:12]
	}
	return trimmed
}
