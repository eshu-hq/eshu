// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

import (
	"context"
	"time"
)

// ImpactNotReadyFailureClass defers security-alert reconciliation until
// the supply-chain impact producers of its scope generation drain.
const ImpactNotReadyFailureClass = "security_alert_reconciliation_impact_not_ready"

// ImpactProducerState counts the supply_chain_impact work items of one scope
// generation by queue status.
type ImpactProducerState struct {
	Pending  int
	Retrying int
	Claimed  int
	Running  int
	// Succeeded counts rows the producer finished successfully.
	Succeeded int
	// Failed counts dead_letter and failed rows: the producer stopped without
	// writing its evidence.
	Failed int
	// Total counts every status, terminal ones included. Zero means no impact
	// work was ever enqueued for the generation.
	Total int
	// NewestInFlightWorkableAt is the latest last-workable time across the
	// in-flight rows: GREATEST(COALESCE(reopened_at, created_at),
	// COALESCE(last_attempt_at, created_at), COALESCE(visible_at, created_at),
	// COALESCE(claim_until, created_at)). It can lie in the future during a
	// retry backoff or a live lease, and is zero when no row is in flight.
	NewestInFlightWorkableAt time.Time
}

// ImpactProducerReadiness reports the state of the supply_chain_impact work of
// one scope generation. An error means the question could not be answered and
// must never be read as ready or not ready. A nil port disables the fence.
type ImpactProducerReadiness interface {
	ImpactProducerState(ctx context.Context, scopeID, generationID string) (ImpactProducerState, error)
}

// InFlight reports how many impact work items are not yet terminal.
func (s ImpactProducerState) InFlight() int {
	return s.Pending + s.Retrying + s.Claimed + s.Running
}

// Settled reports whether the producer ran to completion: at least one impact
// work item exists for the generation and every one of them succeeded. A
// settled producer that wrote no matching finding makes an unmatched decision a
// genuine no-match (#8956). A dead_letter, failed, superseded, or any other
// non-succeeded row, an in-flight row, or no row at all is not settled.
func (s ImpactProducerState) Settled() bool {
	return s.Total > 0 && s.InFlight() == 0 && s.Succeeded == s.Total
}
