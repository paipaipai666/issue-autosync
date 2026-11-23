package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrLeaseHeld means another worker owns the lease for this issue.
var ErrLeaseHeld = errors.New("issue lease is held by another worker")

// ErrLeaseRejected marks a push the remote refused, so callers can re-read the
// lease instead of treating every failure as a network problem.
var ErrLeaseRejected = errors.New("remote rejected the lease push")

const emptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Lease is a claim held in a git ref. The ref is the lock: creating it with a
// non-forced push succeeds for exactly one worker, on any host, because git
// refuses to create a ref that already exists.
type Lease struct {
	Ref      string
	SHA      string
	Owner    string
	Nonce    string
	Deadline time.Time
}

// LeaseRef names the ref that holds the claim for one issue.
func LeaseRef(issueNumber int) string {
	return fmt.Sprintf("refs/heads/auto/lease/issue-%d", issueNumber)
}

// NewLeaseNonce returns a random token so two claims by the same worker are
// still distinguishable.
func NewLeaseNonce() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

// RenderLeaseMessage is the commit message that carries the lease payload.
func RenderLeaseMessage(owner, nonce string, deadline time.Time) string {
	return fmt.Sprintf("lease owner=%s nonce=%s deadline=%s", owner, nonce, deadline.UTC().Format(time.RFC3339))
}

// ParseLeaseMessage reads a lease payload back out of a commit message.
func ParseLeaseMessage(message string) (Lease, error) {
	lease := Lease{}
	for _, field := range strings.Fields(message) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		switch key {
		case "owner":
			lease.Owner = value
		case "nonce":
			lease.Nonce = value
		case "deadline":
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return Lease{}, fmt.Errorf("lease deadline %q is not RFC3339: %w", value, err)
			}
			lease.Deadline = parsed
		}
	}
	if lease.Owner == "" || lease.Nonce == "" || lease.Deadline.IsZero() {
		return Lease{}, fmt.Errorf("lease message %q is missing owner, nonce, or deadline", strings.TrimSpace(message))
	}
	return lease, nil
}

// Expired reports whether the lease deadline has passed at now.
func (lease Lease) Expired(now time.Time) bool {
	return !lease.Deadline.IsZero() && now.After(lease.Deadline)
}

// AcquireLease claims an issue by creating its lease ref. A second worker is
// rejected by the remote, which is the whole point: the claim happens on the
// server, before any agent runs, so the label write no longer decides ownership.
//
// An expired lease is taken over with --force-with-lease against the sha this
// caller read, so two takers cannot both succeed either.
func (manager *Manager) AcquireLease(ctx context.Context, dir string, issueNumber int, owner string, ttl time.Duration, now time.Time) (Lease, bool, error) {
	ref := LeaseRef(issueNumber)
	nonce := NewLeaseNonce()
	deadline := now.Add(ttl).UTC()
	message := RenderLeaseMessage(owner, nonce, deadline)
	sha, err := manager.commitAt(ctx, dir, message)
	if err != nil {
		return Lease{}, false, err
	}
	lease := Lease{Ref: ref, SHA: sha, Owner: owner, Nonce: nonce, Deadline: deadline}

	createErr := manager.pushLease(ctx, dir, sha, ref)
	if createErr == nil {
		return lease, true, nil
	}
	if !errors.Is(createErr, ErrLeaseRejected) {
		return Lease{}, false, createErr
	}

	held, readErr := manager.ReadLease(ctx, dir, ref)
	if readErr != nil {
		return Lease{}, false, readErr
	}
	if !held.Expired(now) {
		return held, false, nil
	}

	// The holder missed its deadline. Replace it, but only if the ref still
	// holds the sha just read: a third worker taking over first wins.
	if takeoverErr := manager.forceLease(ctx, dir, sha, ref, held.SHA); takeoverErr != nil {
		if errors.Is(takeoverErr, ErrLeaseRejected) {
			return held, false, nil
		}
		return Lease{}, false, takeoverErr
	}
	return lease, true, nil
}

// ReadLease fetches the lease ref and returns its payload.
func (manager *Manager) ReadLease(ctx context.Context, dir, ref string) (Lease, error) {
	if err := manager.fetchRef(ctx, dir, ref); err != nil {
		return Lease{}, err
	}
	sha, err := manager.gitAt(ctx, dir, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return Lease{}, err
	}
	message, err := manager.gitAt(ctx, dir, "log", "-1", "--format=%B", "FETCH_HEAD")
	if err != nil {
		return Lease{}, err
	}
	lease, err := ParseLeaseMessage(message)
	if err != nil {
		return Lease{}, err
	}
	lease.Ref = ref
	lease.SHA = strings.TrimSpace(sha)
	return lease, nil
}

// ReleaseLease deletes the lease ref, guarded by the sha this worker holds, so
// a worker that already lost the lease cannot delete the new holder's claim.
func (manager *Manager) ReleaseLease(ctx context.Context, dir string, lease Lease) error {
	if lease.Ref == "" || lease.SHA == "" {
		return nil
	}
	_, err := manager.gitRemoteAt(ctx, dir, "push", "--force-with-lease="+lease.Ref+":"+lease.SHA, "origin", "--delete", lease.Ref)
	if err != nil {
		return err
	}
	return nil
}

// PushBranchFenced pushes the task branch only while the worker still holds its
// lease. Git cannot check an unrelated ref with --force-with-lease, so the fence
// is an atomic push of two refs: the branch and a lease commit that descends from
// the sha this worker holds. If another worker took the lease over, the lease
// update is not a fast-forward and the remote rejects the whole push, which means
// the branch never lands.
func (manager *Manager) PushBranchFenced(ctx context.Context, dir, branch string, lease Lease) error {
	if err := ValidateBranchName(branch); err != nil {
		return err
	}
	if lease.Ref == "" || lease.SHA == "" {
		return manager.PushBranchIn(ctx, dir, branch)
	}
	next, err := manager.extendAt(ctx, dir, lease, time.Now())
	if err != nil {
		return err
	}
	_, pushErr := manager.gitRemoteAt(ctx, dir, "push", "--atomic", "origin",
		branch+":refs/heads/"+branch, next+":"+lease.Ref)
	return classifyRejection(pushErr)
}

func (manager *Manager) commitAt(ctx context.Context, dir, message string) (string, error) {
	out, err := manager.gitAt(ctx, dir, "commit-tree", emptyTreeSHA, "-m", message)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// extendAt builds a lease commit whose parent is the sha this worker holds, so
// the remote accepts it only as a fast-forward from the current lease value.
func (manager *Manager) extendAt(ctx context.Context, dir string, lease Lease, now time.Time) (string, error) {
	message := RenderLeaseMessage(lease.Owner, lease.Nonce, now.AddDate(0, 0, 0))
	out, err := manager.gitAt(ctx, dir, "commit-tree", emptyTreeSHA, "-p", lease.SHA, "-m", message)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (manager *Manager) pushLease(ctx context.Context, dir, sha, ref string) error {
	_, err := manager.gitRemoteAt(ctx, dir, "push", "origin", sha+":"+ref)
	return classifyRejection(err)
}

func (manager *Manager) forceLease(ctx context.Context, dir, sha, ref, expected string) error {
	_, err := manager.gitRemoteAt(ctx, dir, "push", "--force-with-lease="+ref+":"+expected, "origin", sha+":"+ref)
	return classifyRejection(err)
}

func (manager *Manager) fetchRef(ctx context.Context, dir, ref string) error {
	_, err := manager.gitRemoteAt(ctx, dir, "fetch", "origin", ref)
	return err
}

// classifyRejection turns a refused push into ErrLeaseRejected so callers do not
// retry it as a transient network failure.
func classifyRejection(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	for _, marker := range []string{"rejected", "already exists", "stale info", "fetch first"} {
		if strings.Contains(message, marker) {
			return fmt.Errorf("%w: %s", ErrLeaseRejected, message)
		}
	}
	return err
}
