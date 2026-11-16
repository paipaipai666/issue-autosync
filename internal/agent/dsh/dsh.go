package dsh

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
)

type Runner struct {
	cfg config.Config
}

func New(cfg config.Config) *Runner {
	return &Runner{cfg: cfg}
}

func (runner *Runner) Name() string {
	return "dsh"
}

func (runner *Runner) Run(ctx context.Context, taskPrompt, session string) (execx.Result, error) {
	args := []string{
		"--profile", runner.cfg.DSHProfile,
		"--permission-mode", "workspace-write",
		"--approval-policy", "never",
		"--add-dir", filepath.Join(runner.cfg.Workspace, ".git"),
		"--json",
	}
	if session != "" {
		args = append(args, "--session-id", session)
	}
	args = append(args, runner.cfg.DSHArgs...)
	args = append(args, taskPrompt)
	return execx.Run(ctx, runner.cfg.DSHCommand, args, execx.Options{Dir: runner.cfg.Workspace, Timeout: runner.cfg.DSHTimeout})
}

func (runner *Runner) SessionID(output string) string {
	for _, line := range strings.Split(output, "\n") {
		var event struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &event); err != nil {
			continue
		}
		if event.Type == "session" && event.SessionID != "" {
			return event.SessionID
		}
	}
	return ""
}
