package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func leaseClones(t *testing.T) (string, string, string) {
	t.Helper()
	tmp, _ := setupTestRemoteRepo(t)
	bare := filepath.Join(tmp, "remote.git")
	seed := filepath.Join(tmp, "seed")
	second := filepath.Join(tmp, "second")
	runGit(t, tmp, "clone", bare, second)
	for _, dir := range []string{seed, second} {
		runGit(t, dir, "config", "user.email", "worker@example.com")
		runGit(t, dir, "config", "user.name", "worker")
	}
	return bare, seed, second
}

func leaseManager(tmp string) *Manager {
	return New(config.Config{WorkspaceRoot: filepath.Join(tmp, "ws"), GitCommand: "git"}, nil)
}

func TestLeaseAdmitsOneWorkerAndRejectsTheSecond(t *testing.T) {
	tmp, first, second := leaseClones(t)
	ctx := context.Background()
	mgr := leaseManager(tmp)
	now := time.Now()

	held, ok, err := mgr.AcquireLease(ctx, first, 7, "w1", time.Hour, now)
	if err != nil || !ok {
		t.Fatalf("first AcquireLease = (%v, %v), want held", ok, err)
	}
	if held.Ref != LeaseRef(7) || held.Owner != "w1" {
		t.Fatalf("lease = %+v, want ref %s owned by w1", held, LeaseRef(7))
	}

	loser, ok, err := mgr.AcquireLease(ctx, second, 7, "w2", time.Hour, now)
	if err != nil {
		t.Fatalf("second AcquireLease error = %v, want a clean rejection", err)
	}
	if ok {
		t.Fatalf("second AcquireLease held the lease too, so the claim is not atomic")
	}
	if loser.Owner != "w1" {
		t.Fatalf("loser saw owner %q, want the existing holder w1", loser.Owner)
	}
}

func TestLeaseTakeoverNeedsAnExpiredDeadline(t *testing.T) {
	tmp, first, second := leaseClones(t)
	ctx := context.Background()
	mgr := leaseManager(tmp)
	start := time.Now().Add(-4 * time.Hour)

	if _, ok, err := mgr.AcquireLease(ctx, first, 9, "w1", time.Hour, start); err != nil || !ok {
		t.Fatalf("AcquireLease(w1) = (%v, %v), want held", ok, err)
	}

	if _, ok, err := mgr.AcquireLease(ctx, second, 9, "w2", time.Hour, start.Add(30*time.Minute)); err != nil {
		t.Fatalf("AcquireLease(w2) during the deadline error = %v", err)
	} else if ok {
		t.Fatalf("w2 took over a live lease, so the deadline is not enforced")
	}

	taken, ok, err := mgr.AcquireLease(ctx, second, 9, "w2", time.Hour, time.Now())
	if err != nil || !ok {
		t.Fatalf("AcquireLease(w2) after expiry = (%v, %v), want a takeover", ok, err)
	}
	if taken.Owner != "w2" {
		t.Fatalf("takeover owner = %q, want w2", taken.Owner)
	}
}

func TestFencedPushRejectsASupersededWorker(t *testing.T) {
	tmp, first, second := leaseClones(t)
	ctx := context.Background()
	mgr := leaseManager(tmp)
	stale, ok, err := mgr.AcquireLease(ctx, first, 11, "w1", time.Hour, time.Now().Add(-4*time.Hour))
	if err != nil || !ok {
		t.Fatalf("AcquireLease(w1) = (%v, %v), want held", ok, err)
	}
	fresh, ok, err := mgr.AcquireLease(ctx, second, 11, "w2", time.Hour, time.Now())
	if err != nil || !ok {
		t.Fatalf("AcquireLease(w2) takeover = (%v, %v), want held", ok, err)
	}

	for _, dir := range []string{first, second} {
		runGit(t, dir, "branch", "auto/issue-11")
	}
	if err := mgr.PushBranchFenced(ctx, first, "auto/issue-11", stale); err == nil {
		t.Fatalf("the superseded worker pushed anyway, so the landing push is not fenced")
	} else if !errors.Is(err, ErrLeaseRejected) {
		t.Fatalf("the stale push failed for %v, not because the lease moved", err)
	}
	if err := mgr.PushBranchFenced(ctx, second, "auto/issue-11", fresh); err != nil {
		t.Fatalf("the lease holder could not push: %v", err)
	}
}

func TestReleaseSucceedsAfterAFencedPush(t *testing.T) {
	tmp, first, _ := leaseClones(t)
	ctx := context.Background()
	mgr := leaseManager(tmp)
	lease, ok, err := mgr.AcquireLease(ctx, first, 17, "w1", 3*time.Hour, time.Now())
	if err != nil || !ok {
		t.Fatalf("AcquireLease = (%v, %v), want held", ok, err)
	}
	runGit(t, first, "branch", "auto/issue-17")
	if err := mgr.PushBranchFenced(ctx, first, "auto/issue-17", lease); err != nil {
		t.Fatalf("PushBranchFenced: %v", err)
	}
	if err := mgr.ReleaseLease(ctx, first, lease); err != nil {
		t.Fatalf("releasing after our own fenced push failed: %v", err)
	}
	if next, held, err := mgr.AcquireLease(ctx, first, 17, "w2", time.Hour, time.Now()); err != nil || !held {
		t.Fatalf("the lease survived its own release: next=%v held=%v err=%v", next.Ref, held, err)
	}
}

func TestReleaseLeaseKeepsTheNewHolder(t *testing.T) {
	tmp, first, second := leaseClones(t)
	ctx := context.Background()
	mgr := leaseManager(tmp)
	stale, ok, err := mgr.AcquireLease(ctx, first, 13, "w1", time.Hour, time.Now().Add(-4*time.Hour))
	if err != nil || !ok {
		t.Fatalf("AcquireLease(w1) = (%v, %v), want held", ok, err)
	}
	fresh, ok, err := mgr.AcquireLease(ctx, second, 13, "w2", time.Hour, time.Now())
	if err != nil || !ok {
		t.Fatalf("AcquireLease(w2) takeover = (%v, %v), want held", ok, err)
	}

	if err := mgr.ReleaseLease(ctx, first, stale); err == nil {
		t.Fatalf("the stale worker deleted the lease without the guard, so a release is not fenced")
	}
	remaining, err := mgr.ReadLease(ctx, second, LeaseRef(13))
	if err != nil {
		t.Fatalf("ReadLease after the stale release error = %v", err)
	}
	if remaining.Owner != "w2" {
		t.Fatalf("lease owner after the stale release = %q, want w2", remaining.Owner)
	}

	if err := mgr.ReleaseLease(ctx, second, fresh); err != nil {
		t.Fatalf("the holder could not release the lease: %v", err)
	}
	if _, err := mgr.ReadLease(ctx, second, LeaseRef(13)); err == nil {
		t.Fatalf("the lease ref still exists after a holder release")
	}
}

func TestParseLeaseMessageRoundTrip(t *testing.T) {
	deadline := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	parsed, err := ParseLeaseMessage(RenderLeaseMessage("w1", "abc123", deadline))
	if err != nil {
		t.Fatalf("ParseLeaseMessage error = %v", err)
	}
	if parsed.Owner != "w1" || parsed.Nonce != "abc123" || !parsed.Deadline.Equal(deadline) {
		t.Fatalf("parsed = %+v, want w1/abc123/%s", parsed, deadline)
	}
	if _, err := ParseLeaseMessage("lease owner=w1"); err == nil {
		t.Fatalf("an incomplete lease message parsed, so a broken ref would look valid")
	}
	if !parsed.Expired(deadline.Add(time.Minute)) || parsed.Expired(deadline.Add(-time.Minute)) {
		t.Fatalf("Expired does not follow the deadline")
	}
}

func TestLeaseRefIsPerIssue(t *testing.T) {
	if LeaseRef(1) == LeaseRef(2) {
		t.Fatalf("two issues share a lease ref")
	}
	if got := LeaseRef(7); got != "refs/heads/auto/lease/issue-7" {
		t.Fatalf("LeaseRef(7) = %q", got)
	}
}
