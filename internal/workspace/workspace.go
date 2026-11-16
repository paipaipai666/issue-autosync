package workspace

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/paipaipai666/pstack-autosync/internal/config"
	"github.com/paipaipai666/pstack-autosync/internal/execx"
)

type Manager struct {
	Config config.Config
	Logger *log.Logger
}

func New(cfg config.Config, logger *log.Logger) *Manager {
	if logger == nil {
		logger = log.Default()
	}
	return &Manager{Config: cfg, Logger: logger}
}

func (manager *Manager) EnsureRepo(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(manager.Config.Workspace, ".git")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(manager.Config.Workspace), 0o755); err != nil {
		return fmt.Errorf("create workspace parent: %w", err)
	}
	manager.Logger.Printf("cloning %s into %s", manager.Config.Repo, manager.Config.Workspace)
	_, err := execx.RunOK(ctx, manager.Config.GitCommand, []string{"clone", fmt.Sprintf("git@github.com:%s.git", manager.Config.Repo), manager.Config.Workspace}, execx.Options{Dir: filepath.Dir(manager.Config.Workspace)})
	return err
}

func (manager *Manager) PrepareNewBranch(ctx context.Context, branch, upstreamCommit string) error {
	if err := manager.EnsureRepo(ctx); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "fetch", "origin", "--prune"); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "checkout", "-B", branch, "origin/"+manager.Config.BaseBranch); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "reset", "--hard", "origin/"+manager.Config.BaseBranch); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "clean", "-fd"); err != nil {
		return err
	}
	if err := manager.syncSubmodule(ctx); err != nil {
		return err
	}
	return manager.checkoutUpstream(ctx, upstreamCommit)
}

func (manager *Manager) PrepareResume(ctx context.Context, branch string) error {
	if err := manager.EnsureRepo(ctx); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "fetch", "origin", "--prune"); err != nil {
		return err
	}
	if _, err := manager.git(ctx, "checkout", branch); err != nil {
		if _, fallbackErr := manager.git(ctx, "checkout", "-B", branch, "origin/"+branch); fallbackErr != nil {
			return fmt.Errorf("checkout branch %s: %w", branch, err)
		}
	}
	return manager.syncSubmodule(ctx)
}

func (manager *Manager) checkoutUpstream(ctx context.Context, commit string) error {
	if commit == "" {
		return nil
	}
	submodule := filepath.Join(manager.Config.Workspace, "upstream", "cursor-plugins")
	if _, err := manager.gitAt(ctx, submodule, "fetch", "--depth=1", "origin", commit); err != nil {
		if _, fallbackErr := manager.gitAt(ctx, submodule, "fetch", "--unshallow", "origin"); fallbackErr != nil {
			if _, secondErr := manager.gitAt(ctx, submodule, "fetch", "origin"); secondErr != nil {
				return fmt.Errorf("fetch upstream commit %s: %w", commit, err)
			}
		}
	}
	_, err := manager.gitAt(ctx, submodule, "checkout", "--detach", commit)
	return err
}

func (manager *Manager) syncSubmodule(ctx context.Context) error {
	if _, err := manager.git(ctx, "submodule", "sync", "--recursive"); err != nil {
		return err
	}
	_, err := manager.git(ctx, "submodule", "update", "--init", "--recursive")
	return err
}

func (manager *Manager) HasChanges(ctx context.Context) (bool, error) {
	output, err := manager.git(ctx, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(output) != "", nil
}

func (manager *Manager) CommitAll(ctx context.Context, message string) (bool, error) {
	changed, err := manager.HasChanges(ctx)
	if err != nil || !changed {
		return false, err
	}
	if _, err := manager.git(ctx, "add", "-A"); err != nil {
		return false, err
	}
	_, err = manager.git(ctx, "-c", "user.name=pstack-autosync", "-c", "user.email=pstack-autosync@users.noreply.github.com", "commit", "-m", message)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (manager *Manager) PushBranch(ctx context.Context, branch string) error {
	_, err := manager.git(ctx, "push", "--set-upstream", "origin", branch)
	return err
}

func (manager *Manager) DiffCheck(ctx context.Context) (bool, string) {
	result, err := execx.Run(ctx, manager.Config.GitCommand, []string{"diff", "--check"}, execx.Options{Dir: manager.Config.Workspace})
	if err != nil {
		return false, err.Error()
	}
	return result.ExitCode == 0, strings.TrimSpace(result.Stdout + result.Stderr)
}

func (manager *Manager) CurrentBranch(ctx context.Context) (string, error) {
	output, err := manager.git(ctx, "branch", "--show-current")
	return strings.TrimSpace(output), err
}

func (manager *Manager) HeadSHA(ctx context.Context) (string, error) {
	output, err := manager.git(ctx, "rev-parse", "HEAD")
	return strings.TrimSpace(output), err
}

func (manager *Manager) DecisionPath() string {
	return filepath.Join(manager.Config.Workspace, manager.Config.DecisionFile)
}

func (manager *Manager) git(ctx context.Context, args ...string) (string, error) {
	return manager.gitAt(ctx, manager.Config.Workspace, args...)
}

func (manager *Manager) gitAt(ctx context.Context, dir string, args ...string) (string, error) {
	result, err := execx.RunOK(ctx, manager.Config.GitCommand, args, execx.Options{Dir: dir})
	if err != nil {
		return "", err
	}
	return result.Stdout, nil
}
