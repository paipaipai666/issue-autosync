package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestBaseFileIgnoresWhatTheWorktreeSays(t *testing.T) {
	tmp, target := setupTestRemoteRepo(t)
	ctx := context.Background()
	mgr := New(config.Config{WorkspaceRoot: filepath.Join(tmp, "ws"), GitCommand: "git"}, nil)

	baseDir, err := mgr.EnsureBaseRepo(ctx, target)
	if err != nil {
		t.Fatalf("EnsureBaseRepo() error = %v", err)
	}
	configPath := filepath.Join(baseDir, ".github", "issue-autosync.jsonc")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{"verify_commands":["echo base"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, baseDir, "add", "-A")
	runGit(t, baseDir, "-c", "user.name=tester", "-c", "user.email=tester@example.com", "commit", "-m", "add governance file")
	runGit(t, baseDir, "push", "origin", "HEAD:main")
	runGit(t, baseDir, "fetch", "origin", "--prune")

	wtDir, err := mgr.PrepareWorktree(ctx, target, 1, "auto/issue-1", "", "")
	if err != nil {
		t.Fatalf("PrepareWorktree() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "only-worktree.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".github", "issue-autosync.jsonc"), []byte(`{"verify_commands":["echo fake"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	data, found, err := mgr.BaseFile(ctx, target, ".github/issue-autosync.jsonc")
	if err != nil {
		t.Fatalf("BaseFile() error = %v", err)
	}
	if !found {
		t.Fatal("BaseFile() found = false, want the file committed on the base branch")
	}
	if string(data) != `{"verify_commands":["echo base"]}` {
		t.Fatalf("BaseFile() = %q, want the base-branch content, not the worktree copy", string(data))
	}

	if _, found, err := mgr.BaseFile(ctx, target, "only-worktree.txt"); err != nil {
		t.Fatalf("BaseFile() error = %v", err)
	} else if found {
		t.Fatal("BaseFile() found a file that only exists in the worktree")
	}

	if _, _, err := mgr.BaseFile(ctx, target, "../escape"); err == nil {
		t.Fatal("BaseFile() accepted a path that escapes the repository")
	}
}
