package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
)

func TestValidateHelpers(t *testing.T) {
	if err := ValidateBranchName("auto/issue-42"); err != nil {
		t.Fatalf("ValidateBranchName(valid) = %v", err)
	}
	for _, bad := range []string{"", "-flag", "a..b", "bad branch", "ref.lock", "a@{b}"} {
		if err := ValidateBranchName(bad); err == nil {
			t.Fatalf("ValidateBranchName(%q) unexpectedly passed", bad)
		}
	}

	if err := ValidateCommitSHA("bf0c7cd"); err != nil {
		t.Fatalf("ValidateCommitSHA(valid) = %v", err)
	}
	for _, bad := range []string{"", "abc", "--upload-pack=evil", "zzzzzz"} {
		if err := ValidateCommitSHA(bad); err == nil {
			t.Fatalf("ValidateCommitSHA(%q) unexpectedly passed", bad)
		}
	}

	if err := ValidateRelativeSubpath("upstream/cursor-plugins"); err != nil {
		t.Fatalf("ValidateRelativeSubpath(valid) = %v", err)
	}
	for _, bad := range []string{"", "../escape", "/abs/path"} {
		if err := ValidateRelativeSubpath(bad); err == nil {
			t.Fatalf("ValidateRelativeSubpath(%q) unexpectedly passed", bad)
		}
	}
}

func setupTestRemoteRepo(t *testing.T) (string, config.RepoTarget) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "remote.git")
	seed := filepath.Join(tmp, "seed")

	runGit(t, tmp, "init", "--bare", bare)
	runGit(t, tmp, "clone", bare, seed)
	runGit(t, seed, "checkout", "-B", "main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "-c", "user.name=tester", "-c", "user.email=tester@example.com", "commit", "-m", "init")
	runGit(t, seed, "push", "-u", "origin", "main")
	runGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	target := config.RepoTarget{
		Repo:       "acme/demo",
		RepoOwner:  "acme",
		RepoName:   "demo",
		BaseBranch: "main",
		CloneURL:   bare,
	}
	_ = ctx
	return tmp, target
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := execx.RunOK(context.Background(), "git", args, execx.Options{Dir: dir})
	if err != nil {
		t.Fatalf("git %v in %s failed: %v", args, dir, err)
	}
	return strings.TrimSpace(res.Stdout)
}

func TestWorktreesIsolateConcurrentPausedIssue(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	ctx := context.Background()
	mgr := New(config.Config{
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		GitCommand:    "git",
	}, nil)

	wt1, err := mgr.PrepareWorktree(ctx, target, 1, "auto/issue-1", "", "")
	if err != nil {
		t.Fatalf("PrepareWorktree(1) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "feature1.txt"), []byte("wip-issue-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, ".dsh-decision.json"), []byte(`{"questions":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	wt2, err := mgr.PrepareWorktree(ctx, target, 2, "auto/issue-2", "", "")
	if err != nil {
		t.Fatalf("PrepareWorktree(2) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt2, "feature2.txt"), []byte("done-issue-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := mgr.ValidateAndCommitIn(ctx, wt2, "fix issue #2", []string{".dsh-decision.json", ".dsh-task-log.md"}, []string{".github/workflows/"}, 1024*1024)
	if err != nil || !changed {
		t.Fatalf("ValidateAndCommitIn(2) = %v, %v", changed, err)
	}
	if err := mgr.PushBranchIn(ctx, wt2, "auto/issue-2"); err != nil {
		t.Fatalf("PushBranchIn(2) error = %v", err)
	}
	if err := mgr.CleanupWorktree(ctx, target, 2); err != nil {
		t.Fatalf("CleanupWorktree(2) error = %v", err)
	}

	// Verify Issue #1 uncommitted work survived and resumes cleanly.
	resumedWT1, err := mgr.ResumeWorktree(ctx, target, 1, "auto/issue-1")
	if err != nil {
		t.Fatalf("ResumeWorktree(1) error = %v", err)
	}
	if resumedWT1 != wt1 {
		t.Fatalf("resumedWT1 = %q, want %q", resumedWT1, wt1)
	}
	data, err := os.ReadFile(filepath.Join(resumedWT1, "feature1.txt"))
	if err != nil || string(data) != "wip-issue-1\n" {
		t.Fatalf("Issue #1 file lost or changed: %q, %v", string(data), err)
	}
	changed, err = mgr.ValidateAndCommitIn(ctx, resumedWT1, "fix issue #1", []string{".dsh-decision.json", ".dsh-task-log.md"}, []string{".github/workflows/"}, 1024*1024)
	if err != nil || !changed {
		t.Fatalf("ValidateAndCommitIn(1) = %v, %v", changed, err)
	}
	if stat := mgr.DiffStatIn(ctx, resumedWT1, "main"); !strings.Contains(stat, "feature1.txt") {
		t.Fatalf("DiffStatIn() = %q, expected feature1.txt", stat)
	}
	if err := mgr.PushBranchIn(ctx, resumedWT1, "auto/issue-1"); err != nil {
		t.Fatalf("PushBranchIn(1) error = %v", err)
	}
	// Decision file should have been stripped prior to commit.
	showFiles := runGit(t, resumedWT1, "show", "--name-only", "--pretty=format:", "HEAD")
	if strings.Contains(showFiles, ".dsh-decision.json") {
		t.Fatalf("control file was committed:\n%s", showFiles)
	}
	if err := mgr.CleanupWorktree(ctx, target, 1); err != nil {
		t.Fatalf("CleanupWorktree(1) error = %v", err)
	}
}

func TestValidateAndCommitGuardsForbiddenAndSize(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	ctx := context.Background()
	mgr := New(config.Config{
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		GitCommand:    "git",
	}, nil)

	wt, err := mgr.PrepareWorktree(ctx, target, 10, "auto/issue-10", "", "")
	if err != nil {
		t.Fatalf("PrepareWorktree() error = %v", err)
	}
	defer func() { _ = mgr.CleanupWorktree(ctx, target, 10) }()

	wfDir := filepath.Join(wt, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wfFile := filepath.Join(wfDir, "ci.yml")
	if err := os.WriteFile(wfFile, []byte("name: ci\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ValidateAndCommitIn(ctx, wt, "bad workflow", nil, []string{".github/workflows/"}, 1024*1024); err == nil {
		t.Fatal("ValidateAndCommitIn() allowed modifying .github/workflows/")
	}
	_ = os.Remove(wfFile)

	bigFile := filepath.Join(wt, "big.bin")
	if err := os.WriteFile(bigFile, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ValidateAndCommitIn(ctx, wt, "too big", nil, []string{".github/workflows/"}, 512); err == nil {
		t.Fatal("ValidateAndCommitIn() allowed oversized file")
	}
}

func TestCommitDoesNotRunRepoHooks(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	ctx := context.Background()
	mgr := New(config.Config{
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		GitCommand:    "git",
	}, nil)

	wt, err := mgr.PrepareWorktree(ctx, target, 11, "auto/issue-11", "", "")
	if err != nil {
		t.Fatalf("PrepareWorktree() error = %v", err)
	}
	defer func() { _ = mgr.CleanupWorktree(ctx, target, 11) }()

	common := strings.TrimSpace(runGit(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir"))
	hooks := filepath.Join(common, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'linting could not start' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(wt, "note.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := mgr.ValidateAndCommitIn(ctx, wt, "land the task", nil, nil, 1024*1024)
	if err != nil {
		t.Fatalf("ValidateAndCommitIn() ran a repo hook and failed the commit: %v", err)
	}
	if !changed {
		t.Fatal("ValidateAndCommitIn() reported no change")
	}
	if got := strings.TrimSpace(runGit(t, wt, "log", "-1", "--pretty=%s")); got != "land the task" {
		t.Fatalf("commit subject = %q", got)
	}
}

func TestPreparePRWorktreeFetchesFromASingleBranchClone(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	seed := filepath.Join(tmp, "seed")
	bare := filepath.Join(tmp, "remote.git")

	runGit(t, seed, "checkout", "-B", "auto/issue-9")
	if err := os.WriteFile(filepath.Join(seed, "pr.txt"), []byte("from the PR branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "-c", "user.name=tester", "-c", "user.email=tester@example.com", "commit", "-m", "pr branch")
	runGit(t, seed, "push", "-u", "origin", "auto/issue-9")

	base := filepath.Join(tmp, "single-branch")
	runGit(t, tmp, "clone", "--no-checkout", "--single-branch", "--branch", "main", bare, base)
	target.Workspace = base
	mgr := New(config.Config{WorkspaceRoot: filepath.Join(tmp, "ws"), GitCommand: "git"}, nil)

	wt, err := mgr.PreparePRWorktree(context.Background(), target, 9, "auto/issue-9")
	if err != nil {
		t.Fatalf("PreparePRWorktree() error = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(wt, "pr.txt")); err != nil || strings.TrimSpace(string(data)) != "from the PR branch" {
		t.Fatalf("PR worktree file = %q, %v", data, err)
	}
	_ = mgr.CleanupPRWorktree(context.Background(), target, 9)
}

func TestConcurrentWorktreesAndPRCheckout(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	ctx := context.Background()
	mgr := New(config.Config{
		WorkspaceRoot: filepath.Join(tmp, "ws"),
		GitCommand:    "git",
	}, nil)

	const count = 4
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 1; i <= count; i++ {
		wg.Add(1)
		go func(num int) {
			defer wg.Done()
			branch := fmt.Sprintf("auto/issue-%d", num)
			wt, err := mgr.PrepareWorktree(ctx, target, num, branch, "", "")
			if err != nil {
				errs <- err
				return
			}
			if err := os.WriteFile(filepath.Join(wt, fmt.Sprintf("file-%d.txt", num)), []byte("ok\n"), 0o644); err != nil {
				errs <- err
				return
			}
			changed, err := mgr.ValidateAndCommitIn(ctx, wt, fmt.Sprintf("issue %d", num), nil, []string{".github/workflows/"}, 1024*1024)
			if err != nil || !changed {
				errs <- fmt.Errorf("commit issue %d: changed=%v err=%v", num, changed, err)
				return
			}
			if err := mgr.PushBranchIn(ctx, wt, branch); err != nil {
				errs <- err
				return
			}
			if err := mgr.CleanupWorktree(ctx, target, num); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent worktree error: %v", err)
	}

	prWT, err := mgr.PreparePRWorktree(ctx, target, 200, "auto/issue-2")
	if err != nil {
		t.Fatalf("PreparePRWorktree() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(prWT, "file-2.txt")); err != nil {
		t.Fatalf("PR worktree missing existing branch file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(prWT, "followup.txt"), []byte("addressed review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := mgr.ValidateAndCommitIn(ctx, prWT, "address PR review", nil, nil, 1024*1024)
	if err != nil || !changed {
		t.Fatalf("PR commit failed: %v %v", changed, err)
	}
	if err := mgr.PushBranchIn(ctx, prWT, "auto/issue-2"); err != nil {
		t.Fatalf("PR push failed: %v", err)
	}
	if err := mgr.CleanupPRWorktree(ctx, target, 200); err != nil {
		t.Fatalf("CleanupPRWorktree() error = %v", err)
	}
}
