package agent

import (
	"context"
	"fmt"

	"github.com/paipaipai666/issue-autosync/internal/agent/dsh"
	"github.com/paipaipai666/issue-autosync/internal/agent/pi"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

// Runner executes a coding agent prompt inside an isolated workspace.
type Runner interface {
	Name() string
	Run(ctx context.Context, prompt, session string, options execx.Options) (execx.Result, error)
	SessionID(output string) string
	Usage(output string) (runlog.Usage, bool)
}

// New creates the default configured Runner.
func New(cfg config.Config) (Runner, error) {
	return NewForAgent(cfg, cfg.Agent)
}

// NewForAgent creates a Runner for the explicitly specified agent name.
func NewForAgent(cfg config.Config, agentName string) (Runner, error) {
	switch agentName {
	case "dsh":
		return dsh.New(cfg), nil
	case "pi":
		return pi.New(cfg), nil
	default:
		return nil, fmt.Errorf("unknown agent %q (supported: dsh, pi)", agentName)
	}
}
