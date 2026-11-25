package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
)

var commitSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{6,40}$`)

// Manager prepares and guards isolated git worktrees for issue tasks.
type Manager struct {
	Config    config.Config
	Logger    *log.Logger
	repoLocks sync.Map
}

// New creates a workspace Manager.
func New(cfg config.Config, logger *log.Logger) *Manager {
	if logger == nil {
		logger = log.Default()
	}
	return &Manager{Config: cfg, Logger: logger}
}

// ValidateBranchName verifies that branch is safe to pass as a git branch name.
func ValidateBranchName(branch string) error {
	if branch == "" {
		return fmt.Errorf("branch name must not be empty")
	}
	for i := 0; i < len(branch); i++ {
		if branch[i] <= 0x20 || branch[i] == 0x7f {
			return fmt.Errorf("invalid branch %q: whitespace or control characters are not allowed", branch)
		}
	}
	if strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".lock") {
		return fmt.Errorf("invalid branch %q: unsafe boundary", branch)
	}
	if strings.Contains(branch, "..") || strings.Contains(branch, "//") || strings.Contains(branch, "@{") || strings.ContainsAny(branch, "~^:?*[\\") {
		return fmt.Errorf("invalid branch %q: illegal git ref sequence", branch)
	}
	return nil
}

// ValidateCommitSHA verifies that sha is a hex commit identifier.
func ValidateCommitSHA(sha string) error {
	if !commitSHAPattern.MatchString(sha) {
		return fmt.Errorf("invalid commit sha %q: must be 6-40 hex characters", sha)
	}
	return nil
}

// ValidateRelativeSubpath verifies that sub is a safe relative repository path without traversal.
func ValidateRelativeSubpath(sub string) error {
	trimmed := strings.TrimSpace(sub)
	if trimmed == "" {
		return fmt.Errorf("subpath must not be empty")
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return fmt.Errorf("subpath %q must be relative", sub)
	}
	for _, seg := range strings.Split(filepath.ToSlash(trimmed), "/") {
		if seg == ".." {
			return fmt.Errorf("subpath %q must not contain '..'", sub)
		}
	}
	return nil
}

// BaseRepoDir returns the shared local clone path for target.
func (manager *Manager) BaseRepoDir(target config.RepoTarget) string {
	if strings.TrimSpace(target.Workspace) != "" {
		return filepath.Clean(target.Workspace)
	}
	if strings.TrimSpace(manager.Config.WorkspaceRoot) != "" {
		return filepath.Join(manager.Config.WorkspaceRoot, "repos", target.RepoOwner, target.RepoName)
	}
	return filepath.Clean(manager.Config.Workspace)
}

// WorktreeDir returns the isolated per-issue worktree directory for target and issueNumber.
func (manager *Manager) WorktreeDir(target config.RepoTarget, issueNumber int) string {
	return manager.WorktreeDirForKey(target, fmt.Sprintf("issue-%d", issueNumber))
}

// WorktreeDirForKey returns the isolated worktree directory for target and a workspace key (e.g. issue-42 or pr-10).
func (manager *Manager) WorktreeDirForKey(target config.RepoTarget, key string) string {
	if strings.TrimSpace(target.WorktreeDir) != "" {
		return filepath.Join(target.WorktreeDir, key)
	}
	if strings.TrimSpace(target.Workspace) != "" && strings.TrimSpace(manager.Config.WorkspaceRoot) == "" {
		return filepath.Join(filepath.Dir(filepath.Clean(target.Workspace)), ".issue-autosync-worktrees", target.RepoOwner+"-"+target.RepoName, key)
	}
	return filepath.Join(manager.Config.WorkspaceRoot, "worktrees", target.RepoOwner, target.RepoName, key)
}

func (manager *Manager) lockForBaseDir(baseDir string) *sync.Mutex {
	key := filepath.Clean(baseDir)
	actual, _ := manager.repoLocks.LoadOrStore(key, &sync.Mutex{})
	return actual.(*sync.Mutex)
}

// EnsureBaseRepo clones the repository if missing, fetches origin, prunes stale worktrees, and detaches HEAD.
func (manager *Manager) EnsureBaseRepo(ctx context.Context, target config.RepoTarget) (string, error) {
	baseDir := manager.BaseRepoDir(target)
	if strings.TrimSpace(baseDir) == "" || baseDir == "." {
		return "", fmt.Errorf("base workspace path is empty for repo %s", target.Repo)
	}
	if _, err := os.Stat(filepath.Join(baseDir, ".git")); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(baseDir), 0o755); err != nil {
			return "", fmt.Errorf("create workspace parent: %w", err)
		}
		cloneURL := strings.TrimSpace(target.CloneURL)
		if cloneURL == "" {
			cloneURL = fmt.Sprintf("git@github.com:%s.git", target.Repo)
		}
		manager.Logger.Printf("cloning %s into %s", target.Repo, baseDir)
		if err := execx.RetryTransient(ctx, 3, time.Second, func() error {
			_ = os.RemoveAll(baseDir)
			_, cloneErr := execx.RunOK(ctx, manager.gitCommand(), []string{"clone", "--no-checkout", "--", cloneURL, baseDir}, execx.Options{Dir: filepath.Dir(baseDir)})
			return cloneErr
		}); err != nil {
			return "", err
		}
	}

	if _, err := manager.gitRemoteAt(ctx, baseDir, "fetch", "origin", "--prune"); err != nil {
		return "", err
	}
	_, _ = execx.Run(ctx, manager.gitCommand(), []string{"worktree", "prune"}, execx.Options{Dir: baseDir})

	// Detach HEAD in baseDir so any checked-out branch does not block worktree add -B.
	sym, err := execx.Run(ctx, manager.gitCommand(), []string{"symbolic-ref", "-q", "HEAD"}, execx.Options{Dir: baseDir})
	if err == nil && sym.ExitCode == 0 {
		headRes, headErr := execx.RunOK(ctx, manager.gitCommand(), []string{"rev-parse", "--verify", "HEAD"}, execx.Options{Dir: baseDir})
		if headErr == nil {
			sha := strings.TrimSpace(headRes.Stdout)
			if sha != "" {
				_, _ = manager.gitAt(ctx, baseDir, "update-ref", "--no-deref", "HEAD", sha)
			}
		}
	}
	return baseDir, nil
}

// BaseFile reads relPath from origin/<target.BaseBranch>, ignoring the worktree.
//
// Nothing a task does to its own worktree may change the governance files that
// decide whether the task is allowed to land, so those reads go through here.
func (manager *Manager) BaseFile(ctx context.Context, target config.RepoTarget, relPath string) ([]byte, bool, error) {
	if err := ValidateRelativeSubpath(relPath); err != nil {
		return nil, false, fmt.Errorf("base file: %w", err)
	}
	if err := ValidateBranchName(target.BaseBranch); err != nil {
		return nil, false, fmt.Errorf("base branch: %w", err)
	}
	baseDir := manager.BaseRepoDir(target)
	ref := "refs/remotes/origin/" + target.BaseBranch
	spec := ref + ":" + relPath
	if _, err := manager.gitAt(ctx, baseDir, "cat-file", "-e", spec); err != nil {
		return nil, false, nil
	}
	out, err := manager.gitAt(ctx, baseDir, "show", spec)
	if err != nil {
		return nil, false, fmt.Errorf("read %s from %s: %w", relPath, target.BaseBranch, err)
	}
	return []byte(out), true, nil
}

// PrepareWorktree creates a fresh per-issue worktree branched from origin/<target.BaseBranch>.
func (manager *Manager) PrepareWorktree(ctx context.Context, target config.RepoTarget, issueNumber int, branch, upstreamSubmodule, upstreamCommit string) (string, error) {
	if err := ValidateBranchName(branch); err != nil {
		return "", err
	}
	if err := ValidateBranchName(target.BaseBranch); err != nil {
		return "", fmt.Errorf("base branch: %w", err)
	}
	if upstreamCommit != "" {
		if err := ValidateCommitSHA(upstreamCommit); err != nil {
			return "", err
		}
		if upstreamSubmodule != "" {
			if err := ValidateRelativeSubpath(upstreamSubmodule); err != nil {
				return "", fmt.Errorf("upstream submodule: %w", err)
			}
		}
	}

	mu := manager.lockForBaseDir(manager.BaseRepoDir(target))
	mu.Lock()
	baseDir, err := manager.EnsureBaseRepo(ctx, target)
	if err != nil {
		mu.Unlock()
		return "", err
	}
	wtDir := manager.WorktreeDir(target, issueNumber)

	_, _ = execx.Run(ctx, manager.gitCommand(), []string{"worktree", "remove", "--force", wtDir}, execx.Options{Dir: baseDir})
	_ = os.RemoveAll(wtDir)
	_, _ = manager.gitAt(ctx, baseDir, "worktree", "prune")

	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		mu.Unlock()
		return "", fmt.Errorf("create worktree parent: %w", err)
	}
	if _, err := manager.gitAt(ctx, baseDir, "worktree", "add", "--force", "-B", branch, wtDir, "origin/"+target.BaseBranch); err != nil {
		mu.Unlock()
		return "", err
	}
	mu.Unlock()

	if err := manager.syncSubmoduleIfPresent(ctx, wtDir); err != nil {
		return "", err
	}
	if upstreamCommit != "" && upstreamSubmodule != "" {
		if err := manager.checkoutUpstreamIn(ctx, filepath.Join(wtDir, filepath.FromSlash(upstreamSubmodule)), upstreamCommit); err != nil {
			return "", err
		}
	}
	return wtDir, nil
}

// PreparePRWorktree creates an isolated worktree checked out at an existing remote PR branch origin/<branch>.
func (manager *Manager) PreparePRWorktree(ctx context.Context, target config.RepoTarget, prNumber int, branch string) (string, error) {
	if err := ValidateBranchName(branch); err != nil {
		return "", err
	}
	if err := ValidateBranchName(target.BaseBranch); err != nil {
		return "", fmt.Errorf("base branch: %w", err)
	}

	mu := manager.lockForBaseDir(manager.BaseRepoDir(target))
	mu.Lock()
	baseDir, err := manager.EnsureBaseRepo(ctx, target)
	if err != nil {
		mu.Unlock()
		return "", err
	}
	wtDir := manager.WorktreeDirForKey(target, fmt.Sprintf("pr-%d", prNumber))

	_, _ = execx.Run(ctx, manager.gitCommand(), []string{"worktree", "remove", "--force", wtDir}, execx.Options{Dir: baseDir})
	_ = os.RemoveAll(wtDir)
	_, _ = manager.gitAt(ctx, baseDir, "worktree", "prune")

	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		mu.Unlock()
		return "", fmt.Errorf("create PR worktree parent: %w", err)
	}
	if _, err := manager.gitAt(ctx, baseDir, "worktree", "add", "--force", "-B", branch, wtDir, "origin/"+branch); err != nil {
		mu.Unlock()
		return "", err
	}
	mu.Unlock()

	if err := manager.syncSubmoduleIfPresent(ctx, wtDir); err != nil {
		return "", err
	}
	return wtDir, nil
}

// ResumeWorktree preserves an existing paused worktree or recreates it from origin/<branch> / base branch.
func (manager *Manager) ResumeWorktree(ctx context.Context, target config.RepoTarget, issueNumber int, branch string) (string, error) {
	if err := ValidateBranchName(branch); err != nil {
		return "", err
	}
	if err := ValidateBranchName(target.BaseBranch); err != nil {
		return "", fmt.Errorf("base branch: %w", err)
	}

	mu := manager.lockForBaseDir(manager.BaseRepoDir(target))
	mu.Lock()
	baseDir, err := manager.EnsureBaseRepo(ctx, target)
	if err != nil {
		mu.Unlock()
		return "", err
	}
	wtDir := manager.WorktreeDir(target, issueNumber)
	if _, err := os.Stat(filepath.Join(wtDir, ".git")); err == nil {
		mu.Unlock()
		if _, fetchErr := manager.gitRemoteAt(ctx, wtDir, "fetch", "origin", "--prune"); fetchErr != nil {
			return "", fetchErr
		}
		return wtDir, nil
	}

	_ = os.RemoveAll(wtDir)
	_, _ = manager.gitAt(ctx, baseDir, "worktree", "prune")
	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		mu.Unlock()
		return "", fmt.Errorf("create worktree parent: %w", err)
	}

	startPoint := "origin/" + target.BaseBranch
	checkRemote, err := execx.Run(ctx, manager.gitCommand(), []string{"rev-parse", "--verify", "refs/remotes/origin/" + branch}, execx.Options{Dir: baseDir})
	if err == nil && checkRemote.ExitCode == 0 {
		startPoint = "origin/" + branch
	}
	if _, err := manager.gitAt(ctx, baseDir, "worktree", "add", "--force", "-B", branch, wtDir, startPoint); err != nil {
		mu.Unlock()
		return "", err
	}
	mu.Unlock()

	if err := manager.syncSubmoduleIfPresent(ctx, wtDir); err != nil {
		return "", err
	}
	return wtDir, nil
}

// CleanupWorktree removes an issue's temporary worktree and prunes git metadata.
func (manager *Manager) CleanupWorktree(ctx context.Context, target config.RepoTarget, issueNumber int) error {
	return manager.cleanupWorktreeKey(ctx, target, fmt.Sprintf("issue-%d", issueNumber))
}

// CleanupPRWorktree removes a PR feedback temporary worktree and prunes git metadata.
func (manager *Manager) CleanupPRWorktree(ctx context.Context, target config.RepoTarget, prNumber int) error {
	return manager.cleanupWorktreeKey(ctx, target, fmt.Sprintf("pr-%d", prNumber))
}

func (manager *Manager) cleanupWorktreeKey(ctx context.Context, target config.RepoTarget, key string) error {
	baseDir := manager.BaseRepoDir(target)
	wtDir := manager.WorktreeDirForKey(target, key)
	mu := manager.lockForBaseDir(baseDir)
	mu.Lock()
	defer mu.Unlock()

	if _, err := os.Stat(filepath.Join(baseDir, ".git")); err == nil {
		_, _ = execx.Run(ctx, manager.gitCommand(), []string{"worktree", "remove", "--force", wtDir}, execx.Options{Dir: baseDir})
		if rmErr := os.RemoveAll(wtDir); rmErr != nil {
			return rmErr
		}
		_, _ = execx.Run(ctx, manager.gitCommand(), []string{"worktree", "prune"}, execx.Options{Dir: baseDir})
		return nil
	}
	return os.RemoveAll(wtDir)
}

func (manager *Manager) checkoutUpstreamIn(ctx context.Context, submoduleDir, commit string) error {
	if _, err := manager.gitRemoteAt(ctx, submoduleDir, "fetch", "--depth=1", "origin", "--", commit); err != nil {
		if _, fallbackErr := manager.gitRemoteAt(ctx, submoduleDir, "fetch", "--unshallow", "origin"); fallbackErr != nil {
			if _, secondErr := manager.gitRemoteAt(ctx, submoduleDir, "fetch", "origin"); secondErr != nil {
				return fmt.Errorf("fetch upstream commit %s: %w", commit, err)
			}
		}
	}
	_, err := manager.gitAt(ctx, submoduleDir, "checkout", "--detach", commit)
	return err
}

func (manager *Manager) syncSubmoduleIfPresent(ctx context.Context, wtDir string) error {
	if _, err := os.Stat(filepath.Join(wtDir, ".gitmodules")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := manager.gitAt(ctx, wtDir, "submodule", "sync", "--recursive"); err != nil {
		return err
	}
	_, err := manager.gitRemoteAt(ctx, wtDir, "submodule", "update", "--init", "--recursive")
	return err
}

// DiffCheckIn runs git diff --check inside worktreeDir.
func (manager *Manager) DiffCheckIn(ctx context.Context, worktreeDir string) (bool, string) {
	result, err := execx.Run(ctx, manager.gitCommand(), []string{"diff", "--check"}, execx.Options{Dir: worktreeDir})
	if err != nil {
		return false, err.Error()
	}
	return result.ExitCode == 0, strings.TrimSpace(result.Stdout + result.Stderr)
}

// DiffStatIn returns a compact diffstat against origin/<baseBranch> for PR summaries.
func (manager *Manager) DiffStatIn(ctx context.Context, worktreeDir, baseBranch string) string {
	if err := ValidateBranchName(baseBranch); err != nil {
		return ""
	}
	result, err := execx.RunOK(ctx, manager.gitCommand(), []string{"diff", "--stat", "origin/" + baseBranch + "...HEAD"}, execx.Options{Dir: worktreeDir})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(result.Stdout)
}

// UpstreamSummaryIn returns a short oneline commit log for upstreamSubmodule changes compared to origin/<baseBranch>.
func (manager *Manager) UpstreamSummaryIn(ctx context.Context, worktreeDir, upstreamSubmodule, baseBranch string) string {
	if strings.TrimSpace(upstreamSubmodule) == "" {
		return ""
	}
	if err := ValidateRelativeSubpath(upstreamSubmodule); err != nil {
		return ""
	}
	if err := ValidateBranchName(baseBranch); err != nil {
		return ""
	}
	subDir := filepath.Join(worktreeDir, filepath.FromSlash(upstreamSubmodule))
	if _, err := os.Stat(subDir); err != nil {
		return ""
	}

	var oldSHA string
	treeRes, err := execx.RunOK(ctx, manager.gitCommand(), []string{"ls-tree", "origin/" + baseBranch, "--", filepath.ToSlash(upstreamSubmodule)}, execx.Options{Dir: worktreeDir})
	if err == nil {
		fields := strings.Fields(strings.TrimSpace(treeRes.Stdout))
		if len(fields) >= 3 && fields[1] == "commit" && ValidateCommitSHA(fields[2]) == nil {
			oldSHA = fields[2]
		}
	}

	if oldSHA != "" {
		logRes, logErr := execx.RunOK(ctx, manager.gitCommand(), []string{"log", "--oneline", "--no-decorate", "-n", "15", oldSHA + "..HEAD"}, execx.Options{Dir: subDir})
		if logErr == nil && strings.TrimSpace(logRes.Stdout) != "" {
			return strings.TrimSpace(logRes.Stdout)
		}
	}
	showRes, showErr := execx.RunOK(ctx, manager.gitCommand(), []string{"show", "-s", "--oneline", "--no-decorate", "HEAD"}, execx.Options{Dir: subDir})
	if showErr != nil {
		return ""
	}
	return strings.TrimSpace(showRes.Stdout)
}

// ValidateAndCommitIn cleans controlFiles, validates staged paths/sizes, and creates a commit.
func (manager *Manager) ValidateAndCommitIn(ctx context.Context, worktreeDir, message string, controlFiles, forbiddenPaths []string, maxFileSize int64) (bool, error) {
	for _, rel := range controlFiles {
		trimmed := strings.TrimSpace(rel)
		if trimmed == "" {
			continue
		}
		if err := os.Remove(filepath.Join(worktreeDir, filepath.FromSlash(trimmed))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("remove control file %s: %w", trimmed, err)
		}
	}

	statusOut, err := manager.gitAt(ctx, worktreeDir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(statusOut) == "" {
		return false, nil
	}

	if _, err := manager.gitAt(ctx, worktreeDir, "add", "-A"); err != nil {
		return false, err
	}

	stagedOut, err := manager.gitAt(ctx, worktreeDir, "-c", "core.quotePath=false", "diff", "--cached", "--name-only", "-z")
	if err != nil {
		_, _ = execx.Run(ctx, manager.gitCommand(), []string{"reset"}, execx.Options{Dir: worktreeDir})
		return false, err
	}

	for _, entry := range strings.Split(stagedOut, "\x00") {
		if entry == "" {
			continue
		}
		slashPath := filepath.ToSlash(entry)
		if matched, pattern := matchesForbiddenPath(slashPath, forbiddenPaths); matched {
			_, _ = execx.Run(ctx, manager.gitCommand(), []string{"reset"}, execx.Options{Dir: worktreeDir})
			return false, fmt.Errorf("staged change %q violates forbidden path rule %q", slashPath, pattern)
		}
		if maxFileSize > 0 {
			fullPath := filepath.Join(worktreeDir, filepath.FromSlash(slashPath))
			info, statErr := os.Lstat(fullPath)
			if statErr == nil && info.Mode().IsRegular() && info.Size() > maxFileSize {
				_, _ = execx.Run(ctx, manager.gitCommand(), []string{"reset"}, execx.Options{Dir: worktreeDir})
				return false, fmt.Errorf("staged file %q (%d bytes) exceeds max_file_size_bytes (%d)", slashPath, info.Size(), maxFileSize)
			}
		}
	}

	if _, err := manager.gitAt(ctx, worktreeDir, "-c", "user.name=issue-autosync", "-c", "user.email=issue-autosync@users.noreply.github.com", "commit", "--no-verify", "-m", message); err != nil {
		return false, err
	}
	return true, nil
}

func matchesForbiddenPath(slashPath string, patterns []string) (bool, string) {
	for _, raw := range patterns {
		pattern := filepath.ToSlash(strings.TrimSpace(raw))
		pattern = strings.TrimPrefix(pattern, "./")
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "/") {
			if strings.HasPrefix(slashPath, pattern) {
				return true, raw
			}
			continue
		}
		if slashPath == pattern || strings.HasPrefix(slashPath, pattern+"/") {
			return true, raw
		}
	}
	return false, ""
}

// PushBranchIn pushes branch from worktreeDir to origin.
func (manager *Manager) PushBranchIn(ctx context.Context, worktreeDir, branch string) error {
	if err := ValidateBranchName(branch); err != nil {
		return err
	}
	_, err := manager.gitRemoteAt(ctx, worktreeDir, "push", "--set-upstream", "origin", "--", branch)
	return err
}

func (manager *Manager) gitCommand() string {
	if strings.TrimSpace(manager.Config.GitCommand) != "" {
		return manager.Config.GitCommand
	}
	return "git"
}

func (manager *Manager) gitRemoteAt(ctx context.Context, dir string, args ...string) (string, error) {
	var out string
	err := execx.RetryTransient(ctx, 3, time.Second, func() error {
		stdout, runErr := manager.gitAt(ctx, dir, args...)
		if runErr != nil {
			return runErr
		}
		out = stdout
		return nil
	})
	return out, err
}

func (manager *Manager) gitAt(ctx context.Context, dir string, args ...string) (string, error) {
	result, err := execx.RunOK(ctx, manager.gitCommand(), args, execx.Options{Dir: dir})
	if err != nil {
		return "", err
	}
	return result.Stdout, nil
}
