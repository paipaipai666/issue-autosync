package execx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Dir     string
	Env     []string
	Input   string
	Timeout time.Duration
	Stream  io.Writer
}

type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// Run executes a command with timeout, process-group cleanup, bounded memory buffering, and optional live streaming.
func Run(ctx context.Context, name string, args []string, options Options) (Result, error) {
	if options.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, options.Timeout)
		defer cancel()
	}

	command := exec.CommandContext(ctx, name, args...)
	command.Dir = options.Dir
	command.WaitDelay = 10 * time.Second
	configureProcessGroup(command)

	if options.Env != nil {
		command.Env = options.Env
	} else {
		command.Env = os.Environ()
	}
	if options.Input != "" {
		command.Stdin = strings.NewReader(options.Input)
	}

	stdoutBuf := newHeadTailBuffer(defaultHeadLimit, defaultTailLimit)
	stderrBuf := newHeadTailBuffer(defaultHeadLimit, defaultTailLimit)
	if options.Stream != nil {
		sw := &syncWriter{w: options.Stream}
		command.Stdout = io.MultiWriter(stdoutBuf, sw)
		command.Stderr = io.MultiWriter(stderrBuf, sw)
	} else {
		command.Stdout = stdoutBuf
		command.Stderr = stderrBuf
	}

	err := command.Run()
	result := Result{Stdout: stdoutBuf.String(), Stderr: stderrBuf.String()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return result, fmt.Errorf("%s timed out after %s", name, options.Timeout)
	}
	if ctx.Err() != nil {
		return result, fmt.Errorf("%s canceled: %w", name, ctx.Err())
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

func RunShellOK(ctx context.Context, script string, options Options) (Result, error) {
	shell, args := ShellCommand(script)
	return RunOK(ctx, shell, args, options)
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
