// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

// enqueue models specs/formal/ProjectorDuplicateEnqueue.tla: rows are keyed
// by (key, generation) with insert-or-dedup (`ON CONFLICT DO NOTHING`)
// semantics. A new (key, generation) inserts a pending row; a duplicate
// returns the existing row untouched (status/token/attempt preserved), so
// checkInvariants' at-most-one-row-per-(key, generation) rule always holds.
func (s *sim) enqueue(step int, key string, generation int) *item {
	for _, it := range s.items {
		if it.key == key && it.generation == generation {
			s.logf(step, "enqueue %s gen%d deduped -> item%d (status=%s preserved)", key, generation, it.id, it.status)
			return it
		}
	}
	it := &item{id: len(s.items), key: key, generation: generation, status: StatusPending}
	s.items = append(s.items, it)
	s.logf(step, "enqueue %s gen%d inserted item%d", key, generation, it.id)
	return it
}

// doReopen models a replay/reproject request against a row in any live or
// succeeded/dead-letter state (ReducerLease/ProjectorGeneration
// NoLostReopen):
//
//   - terminal (succeeded/dead_letter): reopens to pending with owed set;
//   - claimed/pending/retrying: only flags owed — the row keeps its status,
//     and a claimed row's ack then returns it to pending (see doAck) rather
//     than succeeding it and losing the reopen;
//   - superseded: left alone; a superseded generation never reactivates.
//
// attempt_count and token are never lowered. A claim made after the flag
// (doClaim) clears owed, as does dead-lettering in doFail (ReducerLease.tla
// Fail sets owed'=FALSE); the retrying branch keeps owed.
func (s *sim) doReopen(step int, it *item) {
	switch it.status {
	case StatusSucceeded, StatusDeadLetter:
		it.status, it.owed = StatusPending, true
		s.logf(step, "reopen item%d -> pending owed (attempt=%d preserved)", it.id, it.attempt)
	case StatusClaimed, StatusPending, StatusRetrying:
		it.owed = true
		s.logf(step, "reopen item%d flagged owed (status=%s)", it.id, it.status)
	case StatusSuperseded:
		s.logf(step, "reopen item%d ignored (superseded)", it.id)
	}
}
