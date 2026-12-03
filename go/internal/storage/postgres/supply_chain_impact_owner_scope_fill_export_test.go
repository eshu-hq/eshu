// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Exported production SQL constants for live EXPLAIN (ANALYZE, BUFFERS) proofs
// in package postgres_test (never hand-copied).
var (
	SupplyChainImpactOwnerScopeFillNextPairSQLForTest    = supplyChainImpactOwnerScopeFillNextPairSQL
	SupplyChainImpactOwnerScopeFillChunkSQLForTest       = supplyChainImpactOwnerScopeFillChunkSQL
	SupplyChainImpactOwnerScopeFillVerifySliceSQLForTest = supplyChainImpactOwnerScopeFillVerifySliceSQL
	ClaimAssetDirtyTriggersSQLForTest                    = claimAssetDirtyTriggersSQL
)
