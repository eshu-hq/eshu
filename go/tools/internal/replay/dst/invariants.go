// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import "fmt"

// checkInvariants verifies the core invariants after every step, and after
// each claim/ack in the drain phase.
func (s *sim) checkInvariants() error {
	liveByKey := map[string]int{}
	liveHolders := map[int]int{}
	type keyGen struct {
		key string
		gen int
	}
	rowsByKeyGen := map[keyGen]int{}
	seenIDs := map[int]bool{}
	for _, it := range s.items {
		if seenIDs[it.id] {
			return fmt.Errorf("duplicate item id %d: %w", it.id, ErrInvariant)
		}
		seenIDs[it.id] = true
		rowsByKeyGen[keyGen{it.key, it.generation}]++
		if rowsByKeyGen[keyGen{it.key, it.generation}] > 1 {
			return fmt.Errorf("duplicate row for (key=%s generation=%d): %w", it.key, it.generation, ErrInvariant)
		}
		if it.token < it.maxToken || it.attempt < it.maxAttempt {
			return fmt.Errorf("item%d token/attempt decreased (tok %d<%d or attempt %d<%d): %w",
				it.id, it.token, it.maxToken, it.attempt, it.maxAttempt, ErrInvariant)
		}
		it.maxToken, it.maxAttempt = it.token, it.attempt
		// Strict per-claim advance (ghost claims is ground truth): token and
		// attempt each rise by exactly one per claim, never merely stay
		// monotonic. Mirrors TokenMonotonic in
		// mutants/MutantReducerTokenNotAdvanced.tla.
		if it.token != int64(it.claims) {
			return fmt.Errorf("item%d token not advanced on claim (tok=%d claims=%d): %w",
				it.id, it.token, it.claims, ErrInvariant)
		}
		if it.attempt != it.claims {
			return fmt.Errorf("item%d attempt not advanced on claim (attempt=%d claims=%d): %w",
				it.id, it.attempt, it.claims, ErrInvariant)
		}
		if it.owed && it.status.terminal() {
			return fmt.Errorf("item%d owing a reopen is terminal (%s): %w", it.id, it.status, ErrInvariant)
		}
		if it.status == StatusClaimed && s.clk.Now().Before(it.claimUntil) {
			liveByKey[it.key]++
			if liveByKey[it.key] > 1 {
				return fmt.Errorf("double live lease on conflict key %s: %w", it.key, ErrInvariant)
			}
		}
	}
	for _, w := range s.workers {
		if w.heldID < 0 {
			continue
		}
		it := s.byID(w.heldID)
		if it == nil {
			continue // held row removed: holder carries no lease
		}
		if w.wEpoch == it.rowEpoch &&
			it.status == StatusClaimed && s.clk.Now().Before(it.claimUntil) {
			liveHolders[w.heldID]++
			if liveHolders[w.heldID] > 1 {
				return fmt.Errorf("item%d has two live holders: %w", w.heldID, ErrInvariant)
			}
		}
	}
	for key, gen := range s.activeGen {
		if gen < s.maxActiveGen[key] {
			return fmt.Errorf("scope %s active generation moved backward %d<%d: %w", key, gen, s.maxActiveGen[key], ErrInvariant)
		}
		s.maxActiveGen[key] = gen
	}
	if s.staleAccepted {
		return fmt.Errorf("stale write accepted from a superseded claim: %w", ErrInvariant)
	}
	return nil
}
