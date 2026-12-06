// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package index owns Postgres persistence for the #11943 Stage 2B-1 normalized
// vulnerability catalog indexes (vuln_catalog_package_index,
// vuln_catalog_cpe_index), active asset key indexes (asset_dependency_keys,
// asset_cpe_keys), set-based catalog-to-asset dirty invalidation into
// supply_chain_impact_asset_dirty_triggers, and resumable chunked WAL-paced
// backfill state (supply_chain_impact_catalog_asset_index_state).
//
// Asset key tables reference ingestion_scopes(scope_id) ON DELETE CASCADE (never
// scope_generations) so 2d generation retention pruning of superseded generations
// never cascade-deletes unchanged keys active in the current generation.
// Catalog index tables reference scope_generations(generation_id) ON DELETE
// CASCADE with dedicated generation_id indexes for fast 2d pruning.
package index
