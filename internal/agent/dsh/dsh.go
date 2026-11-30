package dsh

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

// Runner executes tasks via the headless dsh CLI.
type Runner struct {
	cfg config.Config
}

// New creates a dsh Runner.
func New(cfg config.Config) *Runner {
	return &Runner{cfg: cfg}
}

// Name returns the adapter name.
func (runner *Runner) Name() string {
	return "dsh"
}

// Run executes taskPrompt inside options.Dir using a sanitized environment.
func (runner *Runner) Run(ctx context.Context, taskPrompt, session string, options execx.Options) (execx.Result, error) {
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
	cmdName, cmdArgs, err := sandbox.Wrap(runner.cfg, options.Dir, runner.cfg.DSHCommand, runner.args(taskPrompt, session))
	if err != nil {
		return execx.Result{}, err
	}
	return execx.Run(ctx, cmdName, cmdArgs, options)
}

func (runner *Runner) args(taskPrompt, session string) []string {
	args := []string{
		"--profile", runner.cfg.DSHProfile,
		"--permission-mode", "workspace-write",
		"--approval-policy", "never",
		"--json",
	}
	if session != "" {
		args = append(args, "--session-id", session)
	}
	args = append(args, runner.cfg.DSHArgs...)
	args = append(args, taskPrompt)
	return args
}

// SessionID extracts the emitted DSH session ID from JSONL stdout.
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

type usageFields struct {
	Input            int `json:"input"`
	InputTokens      int `json:"inputTokens"`
	Output           int `json:"output"`
	OutputTokens     int `json:"outputTokens"`
	CacheRead        int `json:"cacheRead"`
	CacheReadTokens  int `json:"cacheReadTokens"`
	CacheWrite       int `json:"cacheWrite"`
	CacheWriteTokens int `json:"cacheWriteTokens"`
	TotalTokens      int `json:"totalTokens"`
	Total            int `json:"total"`
	Cost             struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func pickInt(primary, alias int) int {
	if primary != 0 {
		return primary
	}
	return alias
}

func (fields usageFields) usage() runlog.Usage {
	total := pickInt(fields.TotalTokens, fields.Total)
	input := pickInt(fields.Input, fields.InputTokens)
	output := pickInt(fields.Output, fields.OutputTokens)
	if total == 0 {
		total = input + output
	}
	return runlog.Usage{
		Input: input, Output: output,
		CacheRead:  pickInt(fields.CacheRead, fields.CacheReadTokens),
		CacheWrite: pickInt(fields.CacheWrite, fields.CacheWriteTokens),
		Total:      total, CostUSD: fields.Cost.Total,
	}
}

// Usage reports the last usage block in the JSONL stream. DSH's event shapes
// are not pinned by this repo, so a cumulative shape is assumed rather than
// summed, which would double count if the provider repeats totals.
func (runner *Runner) Usage(output string) (runlog.Usage, bool) {
	var last runlog.Usage
	found := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Usage   *usageFields `json:"usage"`
			Message *struct {
				Usage *usageFields `json:"usage"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event.Usage != nil {
			last = event.Usage.usage()
			found = true
			continue
		}
		if event.Message != nil && event.Message.Usage != nil {
			last = event.Message.Usage.usage()
			found = true
		}
	}
	return last, found
}
