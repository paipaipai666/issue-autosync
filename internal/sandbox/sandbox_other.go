//go:build !linux

package sandbox

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func wrapPlatform(cfg config.Config, _, name string, args []string) (string, []string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Sandbox.Mode))
	if mode == "bwrap" {
		return "", nil, fmt.Errorf("bwrap sandbox requires Linux (current OS: %s)", runtime.GOOS)
	}
	return name, args, nil
}

func checkPlatformAvailability(cfg config.SandboxConfig) (bool, string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" || mode == "off" {
		return false, "sandbox mode is off", nil
	}
	if mode == "bwrap" {
		return false, "", fmt.Errorf("bwrap sandbox requires Linux (current OS: %s)", runtime.GOOS)
	}
	return false, fmt.Sprintf("mode=auto (bwrap unavailable on %s; running unsandboxed)", runtime.GOOS), nil
}
