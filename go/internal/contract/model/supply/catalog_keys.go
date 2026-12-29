// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
)

// CatalogAssetIndexKeys is the Layer 0 half of the Postgres boundary backing
// normalized catalog/asset indexes (#11943 Stage 2B-1): readiness gates,
// prior-key snapshots, index syncs, and set-based dirty invalidation. Every
// method names only Layer 0 types, so the storage implementation satisfies it
// without importing an upper package.
//
// The envelope reads (effective delta-overlaid manifest loads and matching
// catalog loads) stay on the upper half of the port beside the evidence
// package: they return fact envelopes, which Layer 0 must not name.
type CatalogAssetIndexKeys interface {
	// IsAssetOwnedEvalReady reports whether the catalog/asset index state has
	// converged for asset-owned evaluation.
	IsAssetOwnedEvalReady(ctx context.Context) (bool, error)
	// IsCutoverReady reports whether the index state has converged for
	// cutover reads.
	IsCutoverReady(ctx context.Context) (bool, error)
	// SnapshotPriorCatalogKeys reads the prior generation's catalog keys.
	SnapshotPriorCatalogKeys(ctx context.Context, sourceScopeID, generationID string) ([]VulnCatalogPackageKey, []VulnCatalogCPEKey, []string, error)
	// SyncVulnCatalogIndex atomically replaces one scope generation's
	// vulnerability catalog index rows.
	SyncVulnCatalogIndex(ctx context.Context, scopeID, generationID string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (written, deleted int64, err error)
	// SyncAssetKeys atomically updates one asset scope's dependency and CPE
	// keys.
	SyncAssetKeys(ctx context.Context, assetScopeID, generationID string, depKeys []AssetDependencyKey, cpeKeys []AssetCPEKey) (written, deleted int64, err error)
	// InvalidateImpactedAssets writes dirty triggers for assets impacted by
	// the given catalog changes.
	InvalidateImpactedAssets(ctx context.Context, sourceScopeID, generationID, cause string, cveIDs []string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (CatalogAssetInvalidationResult, error)
}
