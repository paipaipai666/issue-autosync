package agent

import (
	"context"
	"fmt"

	"github.com/paipaipai666/issue-autosync/internal/agent/dsh"
	"github.com/paipaipai666/issue-autosync/internal/agent/pi"
	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
)

type Runner interface {
	Name() string
	Run(ctx context.Context, prompt, session string) (execx.Result, error)
	SessionID(output string) string
}

func New(cfg config.Config) (Runner, error) {
	switch cfg.Agent {
	case "dsh":
		return dsh.New(cfg), nil
	case "pi":
		return pi.New(cfg), nil
	default:
		return nil, fmt.Errorf("unknown agent %q (supported: dsh, pi)", cfg.Agent)
	}
}
