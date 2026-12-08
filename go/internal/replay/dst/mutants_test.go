// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import (
	"errors"
	"strings"
	"testing"
)

// TestDSTTokenNotAdvancedMutantCaught mirrors
// specs/formal/mutants/MutantReducerTokenNotAdvanced.tla: a claim that does
// not advance the fence token must violate TokenMonotonic.
func TestDSTTokenNotAdvancedMutantCaught(t *testing.T) {
	cfg := DefaultConfig()
	cfg.tokenNotAdvanced = true
	assertMutantCaught(t, cfg, "token not advanced")
}

// TestDSTAttemptNotAdvancedMutantCaught is the attempt_count counterpart of
// MutantReducerTokenNotAdvanced.tla: every claim must advance attempt by one.
func TestDSTAttemptNotAdvancedMutantCaught(t *testing.T) {
	cfg := DefaultConfig()
	cfg.attemptNotAdvanced = true
	assertMutantCaught(t, cfg, "attempt not advanced")
}

func assertMutantCaught(t *testing.T, cfg Config, want string) {
	t.Helper()
	var caught int64
	for seed := int64(1); seed <= 20; seed++ {
		err := Run(seed, cfg)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrInvariant) {
			t.Fatalf("seed %d: error does not wrap ErrInvariant: %v", seed, err)
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("seed %d: error %q does not mention %q", seed, err, want)
		}
		caught = seed
		break
	}
	if caught == 0 {
		t.Fatalf("mutant (%s) not caught in seeds 1..20", want)
	}
	if err := Run(caught, DefaultConfig()); err != nil {
		t.Fatalf("seed %d: correct model must pass, got %v", caught, err)
	}
}

func TestDSTErrNotDrainedWrapsInvariant(t *testing.T) {
	if !errors.Is(ErrNotDrained, ErrInvariant) {
		t.Fatalf("errors.Is(ErrNotDrained, ErrInvariant) = false for %v", ErrNotDrained)
	}
}

func TestDSTDrainChecksInvariantsAfterClaim(t *testing.T) {
	cfg := DefaultConfig()
	cfg.tokenNotAdvanced = true
	err := newSim(1, cfg).drain()
	if !errors.Is(err, ErrInvariant) || !strings.Contains(errString(err), "token not advanced") {
		t.Fatalf("drain with token mutant = %v, want token-not-advanced invariant", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestDSTNoLostReopenFlaggedAckReturnsPending proves the flagged-ACK path is
// reachable: a replay targeting a claimed row sets owed, and that row's ack
// returns it to pending instead of succeeded (NoLostReopenSafety).
func TestDSTNoLostReopenFlaggedAckReturnsPending(t *testing.T) {
	s := newSim(1, DefaultConfig())
	w := s.workers[0]
	s.doClaim(0, w)
	if w.heldID < 0 {
		t.Fatal("claim did not hold an item")
	}
	it := s.byID(w.heldID)
	s.doReopen(1, it)
	if !it.owed || it.status != StatusClaimed {
		t.Fatalf("reopen of claimed row: owed=%v status=%s, want owed claimed", it.owed, it.status)
	}
	s.doAck(2, w)
	if it.status != StatusPending || !it.owed {
		t.Fatalf("flagged ack: status=%s owed=%v, want pending still owed", it.status, it.owed)
	}
	// Make the owed row the only claimable one, then a post-reopen claim pays
	// the debt and its ack may succeed.
	for _, other := range s.items {
		if other.id != it.id {
			other.status = StatusSucceeded
		}
	}
	s.doClaim(3, w)
	if w.heldID != it.id || it.owed {
		t.Fatalf("post-reopen claim: held=%d owed=%v, want item%d paid", w.heldID, it.owed, it.id)
	}
	s.doAck(4, w)
	if it.status != StatusSucceeded && it.status != StatusSuperseded {
		t.Fatalf("post-reopen ack: status=%s, want terminal", it.status)
	}
}

// TestDSTDuplicateEnqueueInsertsOrDedups mirrors
// specs/formal/ProjectorDuplicateEnqueue.tla: enqueue is keyed by
// (key, generation) — a new key inserts, a duplicate preserves the row.
func TestDSTDuplicateEnqueueInsertsOrDedups(t *testing.T) {
	s := newSim(1, DefaultConfig())
	n := len(s.items)
	existing := s.enqueue(0, "scope-a", 1)
	if len(s.items) != n || existing.id != 0 {
		t.Fatalf("duplicate enqueue: len=%d id=%d, want dedup of item0", len(s.items), existing.id)
	}
	fresh := s.enqueue(0, "scope-a", 3)
	if len(s.items) != n+1 || fresh.status != StatusPending {
		t.Fatalf("new enqueue: len=%d status=%s, want one new pending row", len(s.items), fresh.status)
	}
	if again := s.enqueue(0, "scope-a", 3); again != fresh || len(s.items) != n+1 {
		t.Fatalf("re-enqueue of gen3 inserted a duplicate row (len=%d)", len(s.items))
	}
	if err := s.checkInvariants(); err != nil {
		t.Fatalf("invariants after enqueue: %v", err)
	}
	// A hand-forged second row for the same (key, generation) must trip the
	// at-most-one-row invariant.
	s.items = append(s.items, &item{id: len(s.items), key: "scope-a", generation: 3, status: StatusPending})
	err := s.checkInvariants()
	if !errors.Is(err, ErrInvariant) || !strings.Contains(errString(err), "duplicate row") {
		t.Fatalf("duplicate row invariant = %v, want duplicate-row ErrInvariant", err)
	}
}

// TestDSTFlaggedDeadLetterClearsOwed mirrors Fail in
// specs/formal/ReducerLease.tla (dead_letter with owed'=FALSE): a flagged
// row that exhausts its attempts must not dead-letter still owing a reopen.
func TestDSTFlaggedDeadLetterClearsOwed(t *testing.T) {
	s := newSim(1, DefaultConfig())
	w := s.workers[0]
	s.doClaim(0, w)
	if w.heldID < 0 {
		t.Fatal("claim did not hold an item")
	}
	it := s.byID(w.heldID)
	s.doReopen(1, it)
	if !it.owed {
		t.Fatal("reopen of claimed row did not set owed")
	}
	// Force the next fail to be the attempt-8 (dead-letter) fail, keeping
	// token/attempt consistent with the ghost claims count and the fence.
	it.attempt, it.claims, it.token, w.wTok = 8, 8, 8, 8
	s.doFail(2, w)
	if it.status != StatusDeadLetter {
		t.Fatalf("flagged attempt-8 fail: status=%s, want dead_letter", it.status)
	}
	if it.owed {
		t.Fatalf("flagged dead-letter still owed: status=%s owed=%v", it.status, it.owed)
	}
	if err := s.checkInvariants(); err != nil {
		t.Fatalf("invariants after flagged dead-letter: %v", err)
	}
}

func TestDSTSeedZeroReplayable(t *testing.T) {
	if err := Run(0, DefaultConfig()); err != nil {
		t.Fatalf("seed 0 failed: %v", err)
	}
	first, second := RunTrace(0, DefaultConfig()), RunTrace(0, DefaultConfig())
	if strings.Join(first, "\n") != strings.Join(second, "\n") {
		t.Fatal("seed 0 produced different traces")
	}
}
