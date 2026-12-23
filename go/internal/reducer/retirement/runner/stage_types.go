// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import "time"

// QuiesceCounts mirrors the 2q recheck result the wiring layer adapts
// from storage/postgres (the runner stays a leaf and never imports the
// parent postgres package). Every count must be zero for the graph
// retraction to run.
type QuiesceCounts struct {
	LiveGenerations       int64
	ActionableReducerRows int64
	LiveReducerLeases     int64
	LiveProjectorLeases   int64
}

// Quiet reports whether every count is zero.
func (c QuiesceCounts) Quiet() bool {
	return c.LiveGenerations == 0 && c.ActionableReducerRows == 0 &&
		c.LiveReducerLeases == 0 && c.LiveProjectorLeases == 0
}

// BlockingLease names the oldest lease holding the 2b' barrier, adapted
// by the wiring layer from storage/postgres for the operator log.
type BlockingLease struct {
	Domain      string
	PartitionID int
	LeaseOwner  string
	ClaimedAt   *time.Time
}

// ClaimedPurgeRequest is the wiring-adapted lease-guarded purge input
// (storage/postgres ClaimedPurgeRequest): one claimed tombstone at phase
// purge under the lease its claim issued.
type ClaimedPurgeRequest struct {
	RetirementID string
	LeaseOwner   string
	LeaseEpoch   int64
	// ClaimUntil caps the purge transaction at the live lease expiry.
	ClaimUntil time.Time
}

// ClaimedPurgeResult mirrors the storage purge outcome the purge stage
// keys on: completion with its counts, or the designed blocked exit
// (BlockedReason: scope_lock_busy, derive_lock_busy,
// terminal_not_reached with BlockingStatuses naming the live
// generations, or purge_generation_cap_exceeded with BlockedDetail).
type ClaimedPurgeResult struct {
	Completed            bool
	BlockedReason        string
	BlockedDetail        string
	BlockingStatuses     string
	GenerationsPurged    int
	ScopesDeleted        int64
	TaintNodesPruned     int64
	InterprocEdgesPruned int64
	RowsDeleted          map[string]int64
}
