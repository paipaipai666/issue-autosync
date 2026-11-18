package sandbox

import (
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestBuildBwrapArgsOrderingAndIsolation(t *testing.T) {
	cfg := config.Config{
		ConfigPath:    "/etc/issue-autosync.jsonc",
		WorkspaceRoot: "/srv/issue-autosync",
		LogDir:        "/var/log/issue-autosync",
		Sandbox: config.SandboxConfig{
			Mode:        "bwrap",
			ExtraROBind: []string{"/opt/tools"},
			ExtraRWBind: []string{"/var/cache/pnpm"},
			UnshareNet:  true,
		},
	}

	dirs := map[string]bool{
		"/home/issue-sync":              true,
		"/home/issue-sync/.ssh":         true,
		"/home/issue-sync/.config/gh":   true,
		"/var/log/issue-autosync":       true,
		"/srv/issue-autosync/worktrees": true,
	}
	files := map[string]bool{
		"/etc/issue-autosync.jsonc": true,
		"/etc/issue-autosync.env":   true,
	}
	stat := func(path string) (bool, bool) {
		return dirs[path], files[path]
	}

	wtDir := "/srv/issue-autosync/worktrees/acme/demo/issue-42"
	got := BuildBwrapArgs(cfg, wtDir, "/home/issue-sync", stat, "dsh", []string{"--json", "prompt"})
	joined := strings.Join(got, " ")

	// Ensure home is bound BEFORE .ssh and .config/gh are masked with tmpfs.
	homeBindIdx := indexOfSeq(got, "--bind", "/home/issue-sync", "/home/issue-sync")
	sshMaskIdx := indexOfSeq(got, "--tmpfs", "/home/issue-sync/.ssh")
	ghMaskIdx := indexOfSeq(got, "--tmpfs", "/home/issue-sync/.config/gh")
	if homeBindIdx < 0 || sshMaskIdx < 0 || ghMaskIdx < 0 || homeBindIdx > sshMaskIdx || homeBindIdx > ghMaskIdx {
		t.Fatalf("unexpected home/credential mount order in %v", got)
	}

	// Ensure worktrees root is masked BEFORE active worktree dir is created & bound.
	wtRootMaskIdx := indexOfSeq(got, "--tmpfs", "/srv/issue-autosync/worktrees")
	wtDirCreateIdx := indexOfSeq(got, "--dir", wtDir)
	wtBindIdx := indexOfSeq(got, "--bind", wtDir, wtDir)
	if wtRootMaskIdx < 0 || wtDirCreateIdx < wtRootMaskIdx || wtBindIdx < wtDirCreateIdx {
		t.Fatalf("unexpected worktree isolation sequence in %v", got)
	}

	for _, want := range []string{
		"--die-with-parent",
		"--unshare-net",
		"--ro-bind / /",
		"--tmpfs /var/log/issue-autosync",
		"--ro-bind /dev/null /etc/issue-autosync.jsonc",
		"--ro-bind /dev/null /etc/issue-autosync.env",
		"--ro-bind /opt/tools /opt/tools",
		"--bind /var/cache/pnpm /var/cache/pnpm",
		"--chdir " + wtDir,
		"-- dsh --json prompt",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("BuildBwrapArgs missing %q:\n%s", want, joined)
		}
	}
}

func TestWrapOffAndAuto(t *testing.T) {
	cfg := config.Config{Sandbox: config.SandboxConfig{Mode: "off"}}
	name, args, err := Wrap(cfg, "/wt", "dsh", []string{"--json"})
	if err != nil || name != "dsh" || !reflect.DeepEqual(args, []string{"--json"}) {
		t.Fatalf("Wrap(off) = %q, %v, %v", name, args, err)
	}

	// On non-Linux, mode=bwrap errors and mode=auto falls back cleanly.
	if runtime.GOOS != "linux" {
		if _, _, err := Wrap(config.Config{Sandbox: config.SandboxConfig{Mode: "bwrap"}}, "/wt", "dsh", nil); err == nil {
			t.Fatal("expected Wrap(bwrap) to fail on non-Linux")
		}
		name, args, err = Wrap(config.Config{Sandbox: config.SandboxConfig{Mode: "auto"}}, "/wt", "dsh", []string{"a"})
		if err != nil || name != "dsh" || !reflect.DeepEqual(args, []string{"a"}) {
			t.Fatalf("Wrap(auto) non-linux = %q, %v, %v", name, args, err)
		}
	}
}

func indexOfSeq(slice []string, seq ...string) int {
	for i := 0; i+len(seq) <= len(slice); i++ {
		match := true
		for j := range seq {
			if slice[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
