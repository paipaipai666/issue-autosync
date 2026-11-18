package execx

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHeadTailBufferUnderLimit(t *testing.T) {
	buf := newHeadTailBuffer(10, 10)
	_, _ = buf.Write([]byte("hello "))
	_, _ = buf.Write([]byte("world!"))
	if got := buf.String(); got != "hello world!" {
		t.Fatalf("String() = %q, want %q", got, "hello world!")
	}
}

func TestHeadTailBufferExactLimit(t *testing.T) {
	buf := newHeadTailBuffer(5, 5)
	_, _ = buf.Write([]byte("1234567890"))
	if got := buf.String(); got != "1234567890" {
		t.Fatalf("String() = %q, want %q", got, "1234567890")
	}
}

func TestHeadTailBufferTruncatesMiddle(t *testing.T) {
	buf := newHeadTailBuffer(4, 4)
	_, _ = buf.Write([]byte("ABCD"))
	_, _ = buf.Write([]byte("123"))
	_, _ = buf.Write([]byte("4567"))
	want := "ABCD" + truncationBanner + "4567"
	if got := buf.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}

	buf2 := newHeadTailBuffer(4, 4)
	_, _ = buf2.Write([]byte("ABCD"))
	_, _ = buf2.Write([]byte("12"))
	_, _ = buf2.Write([]byte("34"))
	_, _ = buf2.Write([]byte("567"))
	want2 := "ABCD" + truncationBanner + "4567"
	if got := buf2.String(); got != want2 {
		t.Fatalf("ring String() = %q, want %q", got, want2)
	}
}

func TestRunShellOKAndStreaming(t *testing.T) {
	var streamed bytes.Buffer
	res, err := RunShellOK(context.Background(), "echo hello-execx", Options{
		Stream:  &streamed,
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunShellOK() error = %v", err)
	}
	if !strings.Contains(res.Stdout, "hello-execx") {
		t.Fatalf("Stdout = %q, want hello-execx", res.Stdout)
	}
	if !strings.Contains(streamed.String(), "hello-execx") {
		t.Fatalf("Stream = %q, want hello-execx", streamed.String())
	}
}

func TestRunCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	shell, args := ShellCommand("echo should-not-succeed")
	if _, err := Run(ctx, shell, args, Options{}); err == nil {
		t.Fatal("Run() succeeded on canceled context")
	}
}

func TestIsTransientErrorAndRetry(t *testing.T) {
	if IsTransientError(nil) {
		t.Fatal("nil should not be transient")
	}
	if IsTransientError(context.Canceled) || IsTransientError(context.DeadlineExceeded) {
		t.Fatal("context errors should not be retried")
	}
	if IsTransientError(errors.New("permission denied")) {
		t.Fatal("permission denied should not be transient")
	}
	if !IsTransientError(errors.New("gh failed: HTTP 502 Bad Gateway")) {
		t.Fatal("HTTP 502 should be transient")
	}

	attempts := 0
	err := RetryTransient(context.Background(), 3, time.Millisecond, func() error {
		attempts++
		if attempts < 3 {
			return errors.New("TLS handshake timeout")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("RetryTransient() = %v after %d attempts, want nil after 3", err, attempts)
	}

	permAttempts := 0
	err = RetryTransient(context.Background(), 3, time.Millisecond, func() error {
		permAttempts++
		return errors.New("invalid repository name")
	})
	if err == nil || permAttempts != 1 {
		t.Fatalf("expected immediate stop for permanent error, attempts=%d err=%v", permAttempts, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancelAttempts := 0
	err = RetryTransient(ctx, 3, 50*time.Millisecond, func() error {
		cancelAttempts++
		cancel()
		return errors.New("connection reset by peer")
	})
	if err == nil || cancelAttempts != 1 {
		t.Fatalf("expected immediate stop on canceled context, attempts=%d err=%v", cancelAttempts, err)
	}
}
