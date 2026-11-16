package execx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Options struct {
	Dir     string
	Env     []string
	Input   string
	Timeout time.Duration
}

type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

func Run(ctx context.Context, name string, args []string, options Options) (Result, error) {
	if options.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, options.Timeout)
		defer cancel()
	}

	command := exec.CommandContext(ctx, name, args...)
	command.Dir = options.Dir
	if options.Env != nil {
		command.Env = options.Env
	} else {
		command.Env = os.Environ()
	}
	if options.Input != "" {
		command.Stdin = strings.NewReader(options.Input)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	err := command.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("%s timed out after %s", name, options.Timeout)
	}
	if err == nil {
		return result, nil
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		result.ExitCode = exitError.ExitCode()
		return result, nil
	}
	return result, fmt.Errorf("%s could not start: %w", name, err)
}

func RunOK(ctx context.Context, name string, args []string, options Options) (Result, error) {
	result, err := Run(ctx, name, args, options)
	if err != nil {
		return result, err
	}
	if result.ExitCode != 0 {
		detail := strings.TrimSpace(result.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(result.Stdout)
		}
		if detail == "" {
			detail = fmt.Sprintf("exit code %d", result.ExitCode)
		}
		return result, fmt.Errorf("%s failed: %s", name, detail)
	}
	return result, nil
}

func Tail(value string, lines int) string {
	trimmed := strings.TrimRight(value, "\r\n")
	if trimmed == "" || lines <= 0 {
		return trimmed
	}
	parts := strings.Split(trimmed, "\n")
	if len(parts) <= lines {
		return trimmed
	}
	return strings.Join(parts[len(parts)-lines:], "\n")
}
