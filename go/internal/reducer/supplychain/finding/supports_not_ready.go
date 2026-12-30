// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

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
const SupplyChainImpactSupportsNotReadyFailureClass = contractsupply.SupplyChainImpactSupportsNotReadyFailureClass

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
type SupplyChainImpactSupportsNotReadyError = contractsupply.SupplyChainImpactSupportsNotReadyError

// SupplyChainImpactCatalogAssetIndexNotReadyFailureClass classifies a
// non-counting deferral when ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED
// is enabled before supply_chain_impact_catalog_asset_index_state has converged
// (#11943 Stage 2B-1). Enrolled in nonCountingReducerRetryFailureClasses so
// asset passes wait cleanly while the backfill runs without burning attempts.
const SupplyChainImpactCatalogAssetIndexNotReadyFailureClass = contractsupply.SupplyChainImpactCatalogAssetIndexNotReadyFailureClass

// SupplyChainImpactCatalogAssetIndexNotReadyError defers an asset-owned
// supply_chain_impact pass while vuln_catalog_index_v1 or asset_key_index_v1
// has not yet completed in supply_chain_impact_catalog_asset_index_state.
type SupplyChainImpactCatalogAssetIndexNotReadyError = contractsupply.SupplyChainImpactCatalogAssetIndexNotReadyError
