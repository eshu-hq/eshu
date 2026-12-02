// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cache implements the per-generation row count cache for generation
// retention (#11937).
//
// Terminal (superseded or failed) generations cache their closed-mutator
// generation-owned table counts (tables immutable once superseded except via
// chunk predrain or search-index retention) in
// generation_retention_row_count_cache (migration 402) using schema-versioned
// (__complete = Queries.SchemaVersion) and epoch-fenced out-of-band upserts so
// concurrent chunk predrain or search-index drain batches invalidate
// atomically and never wait on cache locks held by an outer prune transaction.
//
// Externally-mutated volatile tables (obligations, reopen fingerprints/owed,
// consumption keys, work items/leases, replay/repair queues, and
// independently-purged intent/phase/acceptance tables) are never cached and
// always run live in Queries.VolatileQuery on every cache-hit or partial-miss
// call. The five batch-dependent content-attribution arms (content_files,
// content_file_references, content_file_secret_lines, content_entities, and
// infra_resource_entities) are never cached per generation; cached live
// file/entity fact flags let batches with zero live content facts skip
// doomed_files and doomed_entities scans completely while preserving exact
// EXCEPT ALL = 0/0 parity with generationRetentionRowCountsQuery.
package cache
