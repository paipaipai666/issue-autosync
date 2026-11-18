package execx

import (
	"context"
	"errors"
	"strings"
	"time"
)

var transientSubstrings = []string{
	"timed out",
	"i/o timeout",
	"tls handshake timeout",
	"connection reset",
	"connection refused",
	"broken pipe",
	"unexpected eof",
	"temporary failure in name resolution",
	"no such host",
	"network is unreachable",
	"http 429",
	"http 500",
	"http 502",
	"http 503",
	"http 504",
	"502 bad gateway",
	"503 service unavailable",
	"504 gateway timeout",
	"secondary rate limit",
	"api rate limit",
	"rpc failed",
	"early eof",
	"the remote end hung up unexpectedly",
	"ssh_exchange_identification",
	"connection closed by remote host",
}

// IsTransientError reports whether err looks like a temporary network, rate-limit, or upstream 5xx failure.
func IsTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, needle := range transientSubstrings {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// RetryTransient retries fn with exponential backoff while IsTransientError(err) is true and ctx is active.
func RetryTransient(ctx context.Context, maxAttempts int, baseDelay time.Duration, fn func() error) error {
	if maxAttempts <= 1 {
		return fn()
	}
	if baseDelay <= 0 {
		baseDelay = time.Second
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		if ctx.Err() != nil || !IsTransientError(lastErr) || attempt == maxAttempts-1 {
			return lastErr
		}
		delay := baseDelay << attempt
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastErr
		case <-timer.C:
		}
	}
	return lastErr
}
