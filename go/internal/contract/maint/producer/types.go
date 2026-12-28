// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"context"
	"errors"
	"time"
)

// Producer settle outcomes, mirroring storage/postgres/activation. The
// runner adds lease_lost and error for a settle that returned an error.
const (
	OutcomeCompleted    = "completed"
	OutcomeObsolete     = "obsolete"
	OutcomeNotOwner     = "not_owner"
	OutcomeMissing      = "missing"
	OutcomeInapplicable = "inapplicable"
)

// ErrLeaseLost reports that the obligation lease expired
// while the settle held its transaction. The transaction rolled back, so the
// reopen did not survive, and the next owner repeats it.
var ErrLeaseLost = errors.New("producer activation obligation lease expired during settle")

// ErrSettleLockTimeout reports that the settle's
// lock_timeout expired while it waited for the scope or obligation row.
// Nothing was written.
var ErrSettleLockTimeout = errors.New("producer activation settle lock timeout")

// Activation is one claimed producer-activation obligation (#7635).
type Activation struct {
	ScopeID      string
	GenerationID string
	LeaseOwner   string
	LeaseToken   int64
	LeaseUntil   time.Time
	CreatedAt    time.Time
}

// SettleResult reports one settle: a closed outcome and
// the reopened rows by consumer domain.
type SettleResult struct {
	Outcome  string
	Reopened map[string]int
}

// Stats is the per-status census of the obligation table.
type Stats struct {
	ByState       map[string]int64
	OldestOpenAge time.Duration
}

// Store is the storage port of the consumer. The Postgres
// implementation is storage/postgres.ProducerActivationRunnerStore. There is
// no catch-up: the activation package documents why a producer catch-up
// would re-owe every pruned generation.
type Store interface {
	ClaimProducerActivation(ctx context.Context, owner string, lease time.Duration) (*Activation, error)
	SettleProducerActivation(ctx context.Context, work Activation) (SettleResult, error)
	PruneProducerActivations(ctx context.Context, retention time.Duration, limit int) (int, error)
	ProducerActivationStats(ctx context.Context) (Stats, error)
}
