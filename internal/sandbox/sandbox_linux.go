//go:build linux

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func wrapPlatform(cfg config.Config, worktreeDir, name string, args []string) (string, []string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Sandbox.Mode))
	if mode == "" || mode == "off" {
		return name, args, nil
	}
	bwrapCmd := strings.TrimSpace(cfg.Sandbox.BwrapCommand)
	if bwrapCmd == "" {
		bwrapCmd = "bwrap"
	}
	resolved, err := exec.LookPath(bwrapCmd)
	if err != nil {
		if mode == "bwrap" {
			return "", nil, fmt.Errorf("sandbox.mode=bwrap requires %q in PATH: %w", bwrapCmd, err)
		}
		return name, args, nil
	}
	homeDir, _ := os.UserHomeDir()
	wrappedArgs := BuildBwrapArgs(cfg, worktreeDir, homeDir, osPathStat, name, args)
	return resolved, wrappedArgs, nil
}

func checkPlatformAvailability(cfg config.SandboxConfig) (bool, string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" || mode == "off" {
		return false, "sandbox mode is off", nil
	}
	bwrapCmd := strings.TrimSpace(cfg.BwrapCommand)
	if bwrapCmd == "" {
		bwrapCmd = "bwrap"
	}
	resolved, err := exec.LookPath(bwrapCmd)
	if err != nil {
		if mode == "bwrap" {
			return false, "", fmt.Errorf("%q not found in PATH: %w", bwrapCmd, err)
		}
		return false, fmt.Sprintf("mode=auto (%q not installed; running unsandboxed)", bwrapCmd), nil
	}
	return true, fmt.Sprintf("mode=%s using %s", mode, resolved), nil
}
