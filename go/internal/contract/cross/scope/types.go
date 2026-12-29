// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ProducerNotReadyFailureClass is the non-counting readiness class reported
// when a consumer's declared producers have not activated yet.
const ProducerNotReadyFailureClass = "cross_scope_producer_not_ready"

// ValueFlowInputsNotReadyFailureClass is the non-counting readiness class
// reported when value-flow inputs are still draining.
const ValueFlowInputsNotReadyFailureClass = "value_flow_inputs_not_ready"

// ReadinessWaitMaxKeys bounds the missing-key sample persisted on a wait row.
const ReadinessWaitMaxKeys = 500

// ProducerNotReadyError marks a cross-scope producer-readiness miss as
// retryable so the durable queue re-runs the consumer once the producer
// activates.
type ProducerNotReadyError[D ~string] struct {
	consumerDomain  D
	scopeID         string
	generationID    string
	ProducerDomains []D
}

// NewProducerNotReadyError builds the readiness error for a consumer whose
// declared producers have not activated for this scope/generation.
func NewProducerNotReadyError[D ~string](
	consumerDomain D,
	scopeID string,
	generationID string,
	producerDomains []D,
) ProducerNotReadyError[D] {
	return ProducerNotReadyError[D]{
		consumerDomain:  consumerDomain,
		scopeID:         scopeID,
		generationID:    generationID,
		ProducerDomains: producerDomains,
	}
}

// Error describes the unready producer domains.
func (e ProducerNotReadyError[D]) Error() string {
	producers := make([]string, 0, len(e.ProducerDomains))
	for _, producer := range e.ProducerDomains {
		producers = append(producers, string(producer))
	}
	return fmt.Sprintf(
		"cross-scope producer(s) %s not active for consumer %s scope %s generation %s",
		strings.Join(producers, ","), e.consumerDomain, e.scopeID, e.generationID,
	)
}

// Retryable reports the readiness miss as retryable.
func (ProducerNotReadyError[D]) Retryable() bool { return true }

// FailureClass returns the non-counting readiness class this error self-reports.
func (ProducerNotReadyError[D]) FailureClass() string {
	return ProducerNotReadyFailureClass
}

// ProducerReadinessByDomain answers readiness for each producer domain.
type ProducerReadinessByDomain[D ~string] map[D]bool

// ProducerReadiness reports per-producer quiescence for a cross-scope consumer.
type ProducerReadiness[D ~string] interface {
	CrossScopeProducersReady(
		ctx context.Context,
		consumer D,
		scopeID string,
		generationID string,
	) (ProducerReadinessByDomain[D], error)
}

// ReadinessWait is the durable readiness-wait ledger row keyed by (scope_id, domain).
type ReadinessWait[D ~string] struct {
	ScopeID                 string
	Domain                  D
	FirstDeferredAt         time.Time
	AnchorEpoch             int64
	RowVersion              int64
	MissingKeys             []string
	MissingCount            int
	MissingFingerprint      string
	CommittedGenerationID   string
	CommittedCycleStartedAt time.Time
	CommittedFingerprint    string
	SettledAt               time.Time
	ClearedAt               time.Time
	UpdatedAt               time.Time
}

// Settled reports whether this wait's bound already expired.
func (w ReadinessWait[D]) Settled() bool { return !w.SettledAt.IsZero() }

// Cleared reports whether this row is a clear tombstone with no missing set.
func (w ReadinessWait[D]) Cleared() bool { return !w.ClearedAt.IsZero() }

// KeysComplete reports whether MissingKeys holds the whole missing set.
func (w ReadinessWait[D]) KeysComplete() bool { return len(w.MissingKeys) == w.MissingCount }

// CommittedInGeneration reports whether the ledger records an earlier commit
// of generationID for this (scope, domain).
func CommittedInGeneration[D ~string](existing ReadinessWait[D], found bool, generationID string) bool {
	return found && generationID != "" && existing.CommittedGenerationID == generationID
}

// ReadinessWaitLedger persists readiness waits keyed by (scope_id, domain).
type ReadinessWaitLedger[D ~string] interface {
	GetReadinessWait(ctx context.Context, scopeID string, domain D) (ReadinessWait[D], bool, error)
	UpsertReadinessWait(ctx context.Context, wait ReadinessWait[D]) error
	ClearReadinessWait(ctx context.Context, wait ReadinessWait[D]) error
}

// CompletionLease is the durable ownership token for one producer domain's
// completion-event backlog.
type CompletionLease[D ~string] struct {
	EventID        int64
	ProducerDomain D
	LeaseOwner     string
	ClaimEpoch     int64
	AttemptCount   int
}

// CompletionResult reports one atomic producer-to-consumer fanout.
type CompletionResult[D ~string] struct {
	ProducerDomain         D
	EventsProcessed        int
	ProducerItemsProcessed int64
	IntentsEnqueued        int
	ManifestMarkersSkipped int
	FanoutDuration         time.Duration
}
