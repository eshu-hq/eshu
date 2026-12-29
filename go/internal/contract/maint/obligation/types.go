// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"context"
	"time"
)

// DefaultActivationLease is how long one claim holds an obligation when the
// operator sets no ESHU_ACTIVATION_OBLIGATION_LEASE override. An obligation
// left open is retried after its lease expires. The 30-minute interim value
// is the arbiter-ruled #7638 item-2 default: the measured 395 s full-corpus
// (984-scope) pass fits inside the lease-minus-a-fifth deadline (24 minutes),
// while the 2-minute default timed out (8 timeouts, 0 completions) and 30
// minutes completed 3/3. Lower back only when a corpus-scale targeted pass
// measurement re-measures p99 far below the deadline.
const DefaultActivationLease = 30 * time.Minute

// DefaultActivationPollInterval is the wait after a cycle that claimed
// nothing when the operator sets no ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL
// override.
const DefaultActivationPollInterval = 10 * time.Second

// DefaultActivationWorkers is the number of concurrent claim loops when the
// operator sets no ESHU_ACTIVATION_OBLIGATION_WORKERS override.
const DefaultActivationWorkers = 1

// Obligation is one claimed exact-generation activation obligation
// (#7584).
type Obligation struct {
	ScopeID      string
	GenerationID string
	LeaseOwner   string
	LeaseToken   int64
	LeaseUntil   time.Time
	CreatedAt    time.Time
}

// FinalizeResult reports one Finalize: a closed outcome, the
// number of deployment_mapping rows whose wake committed, and, for a
// work_pending requeue, the most time before the obligation is claimable
// again.
type FinalizeResult struct {
	Outcome string
	Woken   int
	// RetryAfter is set only when Finalize shortened the lease (work_pending,
	// #12581); the runner reports it as retry_after_seconds. Zero means the
	// outcome kept or ended the claim lease.
	RetryAfter time.Duration
}

// CatchUpPage reports one bounded catch-up page.
type CatchUpPage struct {
	NextCursor string
	Scanned    int
	Inserted   int
}

// Stats is the per-status census of the obligation table.
type Stats struct {
	ByState       map[string]int64
	OldestOpenAge time.Duration
}

// Store is the storage port of the consumer. The
// Postgres implementation is storage/postgres/activation.RunnerStore.
type Store interface {
	ClaimActivation(ctx context.Context, owner string, lease time.Duration) (*Obligation, error)
	FinalizeActivation(ctx context.Context, work Obligation) (FinalizeResult, error)
	RetireActivationInapplicable(ctx context.Context, work Obligation) (FinalizeResult, error)
	CatchUpActivations(ctx context.Context, cursor string, pageSize int) (CatchUpPage, error)
	PruneActivations(ctx context.Context, retention time.Duration, limit int) (int, error)
	ActivationStats(ctx context.Context) (Stats, error)
}

// Maintainer is the maintenance port: it must publish the exact
// generation's backward-evidence phase (and its evidence) when the
// generation can have one. The runner calls it only after a Finalize found
// the phase missing. Whole-corpus maintenance is a test control arm only; it
// is not an admissible shipped implementation (#7584).
type Maintainer interface {
	MaintainActivation(ctx context.Context, work Obligation) error
}
