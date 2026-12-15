// lease_ops_test.go — the operator lease commands' store half (card
// jobs-lease-cmds): ClaimLeaseAs, Leases and ReleaseLeaseAs.
//
// Like the rest of the lease tests these run against a fresh schema per
// test (jobdbtest) and skip without JARVIS_TEST_PG_DSN. The CLI half —
// argument handling and the files-mode refusal — is in
// cmd/jarvis-jobs/db_test.go.
package agentjob

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestClaimLeaseAsNamesTheOwner is the operator claim: the lease is
// stamped for the worker the caller names, not for this CLI process. That
// is the whole difference between ClaimLeaseAs and ClaimLease, and the
// reason a takeover during a mode switch is recorded against the worker
// that will actually beat the lease.
func TestClaimLeaseAsNamesTheOwner(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op1", "opgrp-1", Ready)

	const owner = "node-b/4242/deadbeef"
	job, until, err := s.ClaimLeaseAs(context.Background(), "op1", owner)
	if err != nil {
		t.Fatalf("claim as %s: %v", owner, err)
	}
	if job.ID != "op1" {
		t.Errorf("claimed job id = %q, want op1", job.ID)
	}
	if time.Until(until) <= 0 {
		t.Fatalf("lease_until = %s, want a future time", until.UTC())
	}

	gotOwner, gotUntil := leaseRow(t, pool, "op1")
	if gotOwner == nil || *gotOwner != owner {
		t.Errorf("lease_owner = %v, want %s", gotOwner, owner)
	}
	if gotUntil == nil || !gotUntil.Equal(until.Truncate(time.Microsecond)) && gotUntil.Before(until) {
		// Postgres stores microseconds; compare loosely.
		if gotUntil == nil || gotUntil.UTC().Sub(until.UTC()).Abs() > time.Second {
			t.Errorf("lease_until = %v, want ~%s", gotUntil, until.UTC().Format(time.RFC3339))
		}
	}

	// No keeper for a foreign owner: the beating stays with the process
	// that holds the job. An operator stamping a lease must not silently
	// become the heartbeat of someone else's round.
	if k := s.leaseKeeperFor(); k.heldCount() != 0 {
		t.Errorf("keeper holds %d leases after a foreign claim, want 0", k.heldCount())
	}
}

// TestClaimLeaseAsEmptyOwner refuses an empty worker id at the door — a
// lease stamped with no owner would be released by anyone draining.
func TestClaimLeaseAsEmptyOwner(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op2", "opgrp-2", Ready)

	for _, owner := range []string{"", "   "} {
		_, _, err := s.ClaimLeaseAs(context.Background(), "op2", owner)
		if err == nil {
			t.Errorf("claim with owner %q: want a refusal", owner)
			continue
		}
		if !strings.Contains(err.Error(), "empty") {
			t.Errorf("claim with owner %q: error does not say the id is empty: %v", owner, err)
		}
	}
	owner, _ := leaseRow(t, pool, "op2")
	if owner != nil {
		t.Errorf("lease_owner = %v after a refused claim, want NULL", *owner)
	}
}

// TestClaimLeaseAsLiveLeaseIsRefused is the acceptance criterion for
// `db claim-as`: a job already claimed by a LIVE lease owned by another
// worker is refused with ErrLeaseHeld, and the existing lease is left
// exactly as it was.
func TestClaimLeaseAsLiveLeaseIsRefused(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op3", "opgrp-3", Ready)

	const first = "node-a/1111/aaaa"
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op3", first); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	beforeOwner, beforeUntil := leaseRow(t, pool, "op3")

	_, _, err := s.ClaimLeaseAs(context.Background(), "op3", "node-b/2222/bbbb")
	if !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("second claim: %v, want ErrLeaseHeld", err)
	}
	// The refusal must be a no-op, not a steal.
	afterOwner, afterUntil := leaseRow(t, pool, "op3")
	if afterOwner == nil || *afterOwner != *beforeOwner {
		t.Errorf("lease_owner moved to %v after a refused claim, want %v", afterOwner, beforeOwner)
	}
	if !afterUntil.Equal(*beforeUntil) {
		t.Errorf("lease_until moved from %v to %v after a refused claim", beforeUntil, afterUntil)
	}
}

// TestClaimLeaseAsDeadLeaseTakesOver: a lease whose owner stopped beating
// is claimable by the operator, which is the takeover a stuck round needs.
func TestClaimLeaseAsDeadLeaseTakesOver(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op4", "opgrp-4", Running)
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op4", "node-a/3333/cccc"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	leaseExpire(t, pool, "op4")

	_, until, err := s.ClaimLeaseAs(context.Background(), "op4", "node-b/4444/dddd")
	if err != nil {
		t.Fatalf("takeover of a dead lease: %v", err)
	}
	if time.Until(until) <= 0 {
		t.Errorf("lease_until = %s, want a future time", until.UTC())
	}
	owner, _ := leaseRow(t, pool, "op4")
	if owner == nil || *owner != "node-b/4444/dddd" {
		t.Errorf("lease_owner = %v, want node-b/4444/dddd", owner)
	}
}

// TestLeasesListsByOwner covers drain-node's read half: one worker's
// leases, every worker's when no owner is named, soonest to expire first,
// with dead leases visible and marked.
func TestLeasesListsByOwner(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op5", "opgrp-5", Running)
	leaseSeed(t, pool, "op6", "opgrp-5", Running)
	leaseSeed(t, pool, "op7", "opgrp-6", Running)

	const workerA = "node-a/5555/eeee"
	const workerB = "node-b/6666/ffff"
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op5", workerA); err != nil {
		t.Fatalf("claim op5: %v", err)
	}
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op6", workerA); err != nil {
		t.Fatalf("claim op6: %v", err)
	}
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op7", workerB); err != nil {
		t.Fatalf("claim op7: %v", err)
	}

	// One worker's leases only.
	leases, err := s.Leases(context.Background(), workerA)
	if err != nil {
		t.Fatalf("leases of %s: %v", workerA, err)
	}
	if len(leases) != 2 {
		t.Fatalf("leases of %s = %d (%v), want 2", workerA, len(leases), leases)
	}
	for _, l := range leases {
		if l.Owner != workerA {
			t.Errorf("lease %s listed under %s", l.ID, l.Owner)
		}
		if !l.Live {
			t.Errorf("lease %s marked dead while its owner still beats", l.ID)
		}
	}

	// Every worker's leases.
	all, err := s.Leases(context.Background(), "")
	if err != nil {
		t.Fatalf("all leases: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("all leases = %d (%v), want 3", len(all), all)
	}

	// A worker with nothing held gets an empty list, not an error.
	none, err := s.Leases(context.Background(), "node-c/7777/0000")
	if err != nil {
		t.Fatalf("leases of an idle worker: %v", err)
	}
	if len(none) != 0 {
		t.Errorf("leases of an idle worker = %v, want none", none)
	}

	// A dead lease stays listed — an operator draining a dead node must
	// see what it left behind rather than have it hidden.
	leaseExpire(t, pool, "op6")
	leases, err = s.Leases(context.Background(), workerA)
	if err != nil {
		t.Fatalf("leases after expiry: %v", err)
	}
	if len(leases) != 2 {
		t.Fatalf("leases after expiry = %d, want 2 (the dead one is still listed)", len(leases))
	}
	for _, l := range leases {
		if l.ID == "op6" && l.Live {
			t.Error("op6 marked live after its lease expired")
		}
	}
}

// TestReleaseLeaseAsDrainsAWorker is drain-node --release: the named
// worker's lease goes, the job becomes claimable at once, and the job's
// own status is left alone (a drained job is claimable, not re-queued).
func TestReleaseLeaseAsDrainsAWorker(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op8", "opgrp-8", Running)
	const worker = "node-a/8888/9999"
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op8", worker); err != nil {
		t.Fatalf("claim: %v", err)
	}

	if err := s.ReleaseLeaseAs(context.Background(), "op8", worker); err != nil {
		t.Fatalf("release: %v", err)
	}
	owner, until := leaseRow(t, pool, "op8")
	if owner != nil {
		t.Errorf("lease_owner = %v after release, want NULL", *owner)
	}
	if until != nil {
		t.Errorf("lease_until = %v after release, want NULL", until)
	}
	// The status is untouched: draining releases the job, it does not
	// decide where the job goes.
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM jobs WHERE id = $1`, "op8").Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != Running {
		t.Errorf("status = %q after release, want it left as running", status)
	}

	// And the job is claimable again by someone else straight away.
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op8", "node-b/1212/abcd"); err != nil {
		t.Errorf("job not claimable after a drain: %v", err)
	}
}

// TestReleaseLeaseAsWrongOwner is refused rather than overwriting a lease
// that has already moved on — draining a node must not steal a job some
// other worker claimed in the meantime.
func TestReleaseLeaseAsWrongOwner(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op9", "opgrp-9", Running)
	if _, _, err := s.ClaimLeaseAs(context.Background(), "op9", "node-a/1313/ef01"); err != nil {
		t.Fatalf("claim: %v", err)
	}

	err := s.ReleaseLeaseAs(context.Background(), "op9", "node-b/1414/ef02")
	if err == nil {
		t.Fatal("releasing another worker's lease: want a refusal")
	}
	if !strings.Contains(err.Error(), "no lease held") {
		t.Errorf("refusal does not say the owner does not hold it: %v", err)
	}
	owner, _ := leaseRow(t, pool, "op9")
	if owner == nil || *owner != "node-a/1313/ef01" {
		t.Errorf("lease_owner = %v after a refused release, want it untouched", owner)
	}
}

// TestReleaseLeaseAsUntracksOwnKeeper: releasing your own lease stops the
// keeper beating for it, the same as ReleaseLease.
func TestReleaseLeaseAsUntracksOwnKeeper(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "op10", "opgrp-10", Ready)

	if _, _, err := s.ClaimLeaseAs(context.Background(), "op10", WorkerID()); err != nil {
		t.Fatalf("claim as this process: %v", err)
	}
	if k := s.leaseKeeperFor(); k.heldCount() != 1 {
		t.Fatalf("keeper holds %d after our own claim, want 1", k.heldCount())
	}
	if err := s.ReleaseLeaseAs(context.Background(), "op10", WorkerID()); err != nil {
		t.Fatalf("release our own: %v", err)
	}
	if k := s.leaseKeeperFor(); k.heldCount() != 0 {
		t.Errorf("keeper still holds %d after releasing our own lease, want 0", k.heldCount())
	}
}