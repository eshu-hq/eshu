// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package observabilityassets persists bounded current-state observability
// assets (dashboards, folders, datasources, alert/recording rules, contact
// points, active alerts, scrape targets, log streams, traced services, and
// service-graph edges) into the Postgres observability_assets_current table
// (migration 474).
//
// [Store.ReplaceScopeGeneration] applies one committed scope generation in a
// single transaction under a per-scope advisory lock keyed via
// hashtextextended: it checks that the generation has not been superseded,
// upserts rows in 500-row UNNEST batches guarded by the generation-aware
// fence (within one generation: fencing_token, then observed_at; across
// generations: observed_at, then fencing_token, then generation_id
// bytewise), removes tombstoned rows under the same fence, and prunes
// absent rows only for complete generations.
//
// [Store.ProbeScope] is the #12436 zero-refresh probe: one statement with a
// bounded EXISTS on a scope_id-leading index plus the scope's
// active_generation_id, which the reducer runs under the scope's conflict
// lease to decide whether an empty complete generation is superseded or has
// prior rows to prune.
//
// Security invariant: no column carries raw log bodies, trace payloads,
// datasource credentials, or webhook secrets.
package observabilityassets
