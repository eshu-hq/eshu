// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"time"

	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// Store is the narrow claim-store seam the runner needs. The Postgres
// claim store (storage/postgres/retirement) satisfies it directly.
type Store interface {
	ClaimNext(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*pgretirement.ClaimedRetirement, error)
	Heartbeat(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, leaseTTL time.Duration) (time.Time, error)
	CompareAndSetPlanHash(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPlanHash, newPlanHash string) error
	Park(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, blockedReason string, nextAttemptAt time.Time) error
	Fail(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, failureClass string, failureDetails []byte) error
}

// Stage is one sequential unit of retirement work for a claimed tombstone.
// Stages own their durable progress (phase and cursor writes); RunOnce
// parks the row back to pending after the stage list so the next attempt
// resumes from that progress, unless a stage finalized the row
// complete/done (the purge stage), which RunOnce reports completed.
type Stage interface {
	Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error
}

// MaintenanceGate is the optional shared reducer maintenance admission gate.
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// Config configures the runner loop. Zero durations take the defaults.
type Config struct {
	PollInterval       time.Duration
	LeaseOwner         string
	LeaseTTL           time.Duration
	HeartbeatInterval  time.Duration
	EmptyStagesBackoff time.Duration
}

func (c Config) pollInterval() time.Duration {
	if c.PollInterval <= 0 {
		return defaultPollInterval
	}
	return c.PollInterval
}

func (c Config) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultLeaseTTL
	}
	return c.LeaseTTL
}

// heartbeatInterval renews at least three times per lease: an explicit
// interval at or past the TTL would let the lease lapse between renewals,
// so it clamps to a third of the TTL.
func (c Config) heartbeatInterval() time.Duration {
	third := c.leaseTTL() / 3
	if c.HeartbeatInterval <= 0 || c.HeartbeatInterval >= c.leaseTTL() {
		return third
	}
	return c.HeartbeatInterval
}

func (c Config) emptyStagesBackoff() time.Duration {
	if c.EmptyStagesBackoff <= 0 {
		return defaultEmptyStagesBackoff
	}
	return c.EmptyStagesBackoff
}

// CycleResult summarizes one RunOnce execution.
type CycleResult struct {
	Claimed      bool
	RetirementID string
	LeaseEpoch   int64
	TookOver     bool
	StagesRun    int
	Parked       bool
	Failed       bool
	// Completed: the final stage finalized the tombstone complete/done.
	Completed bool
	Duration  time.Duration
}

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
