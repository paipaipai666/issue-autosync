package sandbox

import (
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

// PathStatFunc reports whether a filesystem path exists as a directory or regular file.
type PathStatFunc func(path string) (isDir bool, isFile bool)

func osPathStat(path string) (isDir bool, isFile bool) {
	info, err := os.Stat(path)
	if err != nil {
		return false, false
	}
	return info.IsDir(), !info.IsDir()
}

// Wrap wraps command name and args with bubblewrap when configured and supported on the current OS.
func Wrap(cfg config.Config, worktreeDir, name string, args []string) (string, []string, error) {
	return wrapPlatform(cfg, worktreeDir, name, args)
}

// CheckAvailability reports whether bubblewrap isolation can run under cfg.
func CheckAvailability(cfg config.SandboxConfig) (active bool, detail string, err error) {
	return checkPlatformAvailability(cfg)
}

// BuildBwrapArgs constructs bubblewrap CLI arguments that keep the host root read-only,
// mask host credentials/configs/logs/sibling worktrees, and expose only worktreeDir as writable.
func BuildBwrapArgs(cfg config.Config, worktreeDir, homeDir string, stat PathStatFunc, name string, args []string) []string {
	if stat == nil {
		stat = osPathStat
	}

	bwrapArgs := []string{"--die-with-parent"}
	if cfg.Sandbox.UnshareNet {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}

	bwrapArgs = append(bwrapArgs,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	)

	homeSlash := cleanSlash(homeDir)
	if homeSlash != "" {
		if isDir, _ := stat(homeDir); isDir {
			bwrapArgs = append(bwrapArgs, "--bind", homeSlash, homeSlash)
			sshDir := pathpkg.Join(homeSlash, ".ssh")
			if isDirSSH, _ := stat(sshDir); isDirSSH {
				bwrapArgs = append(bwrapArgs, "--tmpfs", sshDir)
			}
			ghDir := pathpkg.Join(homeSlash, ".config/gh")
			if isDirGH, _ := stat(ghDir); isDirGH {
				bwrapArgs = append(bwrapArgs, "--tmpfs", ghDir)
			}
		}
	}

	if logDir := cleanSlash(cfg.LogDir); logDir != "" {
		if isDir, _ := stat(cfg.LogDir); isDir {
			bwrapArgs = append(bwrapArgs, "--tmpfs", logDir)
		}
	}

	seenFiles := make(map[string]bool)
	secretFiles := []string{
		cfg.ConfigPath,
		"/etc/issue-autosync.env",
		"/etc/issue-autosync.jsonc",
		"/etc/issue-autosync.token",
	}
	for _, raw := range secretFiles {
		p := cleanSlash(raw)
		if p == "" || seenFiles[p] {
			continue
		}
		seenFiles[p] = true
		if _, isFile := stat(raw); isFile {
			bwrapArgs = append(bwrapArgs, "--ro-bind", "/dev/null", p)
		}
	}

	wtSlash := cleanSlash(worktreeDir)
	wtRootSlash := ""
	if strings.TrimSpace(cfg.WorkspaceRoot) != "" {
		wtRootSlash = pathpkg.Join(cleanSlash(cfg.WorkspaceRoot), "worktrees")
	}
	if wtRootSlash != "" && wtSlash != "" && strings.HasPrefix(wtSlash, wtRootSlash+"/") {
		if isDir, _ := stat(wtRootSlash); isDir {
			bwrapArgs = append(bwrapArgs, "--tmpfs", wtRootSlash)
		}
	}
	if wtSlash != "" {
		bwrapArgs = append(bwrapArgs, "--dir", wtSlash, "--bind", wtSlash, wtSlash)
	}

	for _, ro := range cfg.Sandbox.ExtraROBind {
		if p := cleanSlash(ro); p != "" {
			bwrapArgs = append(bwrapArgs, "--ro-bind", p, p)
		}
	}
	for _, rw := range cfg.Sandbox.ExtraRWBind {
		if p := cleanSlash(rw); p != "" {
			bwrapArgs = append(bwrapArgs, "--bind", p, p)
		}
	}

	if wtSlash != "" {
		bwrapArgs = append(bwrapArgs, "--chdir", wtSlash)
	}
	bwrapArgs = append(bwrapArgs, "--", name)
	bwrapArgs = append(bwrapArgs, args...)
	return bwrapArgs
}

func cleanSlash(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return pathpkg.Clean(filepath.ToSlash(trimmed))
}
