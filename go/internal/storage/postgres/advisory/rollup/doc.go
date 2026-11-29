// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rollup owns the Postgres storage layer for the precomputed advisory
// catalog read model (advisory_catalog_rollup and its supporting tables from
// migration 375).
//
// It exports the canonical SQL CTE fragments shared with the live catalog
// reader (go/internal/query/supply/chain/advisory) so both paths stay
// byte-identical, plus Store methods for bounded dirty-scope drains with
// one-hop GHSA advisory_norm expansion, bounded resumable full sweeps with
// persisted sweep_cursor state, and readiness checks against
// advisory_catalog_rollup_state.
package rollup
