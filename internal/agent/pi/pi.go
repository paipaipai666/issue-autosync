package pi

import (
	"context"
	"encoding/json"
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
	return "pi"
}

func (runner *Runner) Run(ctx context.Context, taskPrompt, _ string) (execx.Result, error) {
	return execx.Run(ctx, runner.cfg.PiCommand, runner.args(taskPrompt), execx.Options{Dir: runner.cfg.Workspace, Timeout: runner.cfg.DSHTimeout})
}

func (runner *Runner) args(taskPrompt string) []string {
	args := []string{"--print", "--no-session", "--approve"}
	args = append(args, runner.cfg.PiArgs...)
	args = append(args, taskPrompt)
	return args
}

func (runner *Runner) SessionID(output string) string {
	for _, line := range strings.Split(output, "\n") {
		var event struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &event); err != nil {
			continue
		}
		if event.Type == "session" && event.ID != "" {
			return event.ID
		}
	}
	return ""
}
