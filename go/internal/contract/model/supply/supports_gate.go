// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
	"fmt"
)

// SupplyChainImpactWinnersSupportsGateReader reads the gate. Implemented by
// supplywinners.SupplyChainImpactWinnersStore.
type SupplyChainImpactWinnersSupportsGateReader interface {
	WinnersSupportsGate(ctx context.Context) (SupplyChainImpactWinnersSupportsGate, error)
}

// SupplyChainImpactWinnersSupportsGate is what one gate read reports.
type SupplyChainImpactWinnersSupportsGate struct {
	// Ready is the maintainer's supports gate verdict. The storage gate is
	// unconditionally ready since #12921; the field keeps the gate contract.
	Ready bool
	// FullNeeded is true when the supports marker completed after the winners
	// watermark was last committed: the winners were last written before the
	// table they now read was complete, so one full must run. Both stamps are
	// durable rows, read by one statement. It is meaningful only when Ready.
	FullNeeded bool
}

// SupplyChainImpactCatalogAssetIndexNotReadyError defers an asset-owned
// supply_chain_impact pass while vuln_catalog_index_v1 or asset_key_index_v1
// has not yet completed in supply_chain_impact_catalog_asset_index_state.
type SupplyChainImpactCatalogAssetIndexNotReadyError struct {
	ScopeID string
}

// SupplyChainImpactCatalogAssetIndexNotReadyFailureClass classifies a
// non-counting deferral when ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED
// is enabled before supply_chain_impact_catalog_asset_index_state has converged
// (#11943 Stage 2B-1). Enrolled in nonCountingReducerRetryFailureClasses so
// asset passes wait cleanly while the backfill runs without burning attempts.
const SupplyChainImpactCatalogAssetIndexNotReadyFailureClass = "supply_chain_impact_catalog_asset_index_not_ready"

// SupplyChainImpactSupportsNotReadyError is the one refusal every reducer-side
// reader of the supports table returns while the table is not ready. The reader
// refuses instead of answering from a partial table: an empty or short answer
// would silently drop findings from a decision, a retraction or a reopen. The
// refusal is retryable and an expected wait, so the queue defers the intent
// without spending an attempt and the service records it as deferred, not
// failed.
//
// A readiness probe that itself fails is not this error: it keeps its own
// classification and never takes the non-counting class.
type SupplyChainImpactSupportsNotReadyError struct {
	// Reader names the reader that refused (the reader label of
	// eshu_dp_supply_chain_impact_supports_reads_total).
	Reader string
}

// SupplyChainImpactSupportsNotReadyFailureClass classifies a reducer-side read
// of the per-support table refused because the supports backfill has not
// completed at this binary's contract version, or the old-writer fence still
// holds dirty scopes (#10880 PR-B2, arbiter-b2c decision 2). It is enrolled in
// nonCountingReducerRetryFailureClasses
// (go/internal/storage/postgres/queue/reducer/readiness_sql.go): the backfill
// takes hours on a large install, and a counting class would dead-letter the
// intent after about three minutes. It is deliberately not parked under a wait
// kind (a not-a-wait row in WaitingDeferralMap): the park-time satisfied check
// would reopen at once, so the retry timer is the only wake.
const SupplyChainImpactSupportsNotReadyFailureClass = "supply_chain_impact_supports_not_ready"

// Error implements error.
func (e *SupplyChainImpactSupportsNotReadyError) Error() string {
	return fmt.Sprintf("supply chain impact supports are not ready for reader %q: the backfill has not completed at this contract version or the old-writer fence is not empty", e.Reader)
}

// Error implements error.
func (e *SupplyChainImpactCatalogAssetIndexNotReadyError) Error() string {
	return fmt.Sprintf("supply chain impact catalog/asset index is not ready for scope %q: backfill markers have not yet converged", e.ScopeID)
}

// Retryable marks the refusal retryable: it clears when the backfill completes.
func (*SupplyChainImpactSupportsNotReadyError) Retryable() bool { return true }

// ExpectedWait marks the refusal as a designed wait, recorded as deferred.
func (*SupplyChainImpactSupportsNotReadyError) ExpectedWait() bool { return true }

// FailureClass names the non-counting readiness class for the queue.
func (*SupplyChainImpactSupportsNotReadyError) FailureClass() string {
	return SupplyChainImpactSupportsNotReadyFailureClass
}

// Retryable marks the deferral retryable: it clears once backfill markers converge.
func (*SupplyChainImpactCatalogAssetIndexNotReadyError) Retryable() bool { return true }

// ExpectedWait marks the deferral as a designed wait recorded as deferred.
func (*SupplyChainImpactCatalogAssetIndexNotReadyError) ExpectedWait() bool { return true }

// FailureClass returns the non-counting readiness failure class.
func (*SupplyChainImpactCatalogAssetIndexNotReadyError) FailureClass() string {
	return SupplyChainImpactCatalogAssetIndexNotReadyFailureClass
}
