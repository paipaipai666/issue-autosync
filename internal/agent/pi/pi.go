package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	"github.com/paipaipai666/issue-autosync/internal/sandbox"
)

// Runner executes tasks via the Pi coding agent CLI.
type Runner struct {
	cfg config.Config
}

// New creates a pi Runner.
func New(cfg config.Config) *Runner {
	return &Runner{cfg: cfg}
}

// Name returns the adapter name.
func (runner *Runner) Name() string {
	return "pi"
}

// Run executes taskPrompt inside options.Dir using a sanitized environment.
func (runner *Runner) Run(ctx context.Context, taskPrompt, _ string, options execx.Options) (execx.Result, error) {
	if options.Dir == "" {
		options.Dir = runner.cfg.Workspace
	}
	if options.Timeout <= 0 {
		if runner.cfg.ImplTimeout > 0 {
			options.Timeout = runner.cfg.ImplTimeout
		} else {
			options.Timeout = runner.cfg.DSHTimeout
		}
	}
	if options.Env == nil {
		emptyGH := filepath.Join(os.TempDir(), "issue-autosync-empty-gh")
		_ = os.MkdirAll(emptyGH, 0o700)
		options.Env = config.SanitizeAgentEnv(os.Environ(), emptyGH, runner.cfg.EnvStrip)
	}
	cmdName, cmdArgs, err := sandbox.Wrap(runner.cfg, options.Dir, runner.cfg.PiCommand, runner.args(taskPrompt))
	if err != nil {
		return execx.Result{}, err
	}
	return execx.Run(ctx, cmdName, cmdArgs, options)
}

func (runner *Runner) args(taskPrompt string) []string {
	args := []string{"--print", "--no-session", "--approve", "--mode", "json"}
	args = append(args, runner.cfg.PiArgs...)
	args = append(args, taskPrompt)
	return args
}

// SessionID extracts a session identifier if emitted in JSONL output.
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

type usageFields struct {
	Input       int `json:"input"`
	Output      int `json:"output"`
	CacheRead   int `json:"cacheRead"`
	CacheWrite  int `json:"cacheWrite"`
	TotalTokens int `json:"totalTokens"`
	Cost        struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func (fields usageFields) usage() runlog.Usage {
	total := fields.TotalTokens
	if total == 0 {
		total = fields.Input + fields.Output
	}
	return runlog.Usage{
		Input: fields.Input, Output: fields.Output,
		CacheRead: fields.CacheRead, CacheWrite: fields.CacheWrite,
		Total: total, CostUSD: fields.Cost.Total,
	}
}

// Usage sums the usage each completed assistant message reported. A stream that
// only carries cumulative updates falls back to the last one.
func (runner *Runner) Usage(output string) (runlog.Usage, bool) {
	var summed, last runlog.Usage
	sawMessage, sawUpdate := false, false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Type    string       `json:"type"`
			Usage   *usageFields `json:"usage"`
			Message *struct {
				Usage *usageFields `json:"usage"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		switch event.Type {
		case "message_end":
			if event.Message != nil && event.Message.Usage != nil {
				summed.Add(event.Message.Usage.usage())
				sawMessage = true
			}
		case "message_update":
			if event.Usage != nil {
				last = event.Usage.usage()
				sawUpdate = true
			}
		}
	}
	if sawMessage {
		return summed, true
	}
	if sawUpdate {
		return last, true
	}
	return runlog.Usage{}, false
}
