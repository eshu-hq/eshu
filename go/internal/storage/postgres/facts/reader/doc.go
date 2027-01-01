// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reader is the generic fact read port for declarative rule packs.
//
// FactReader serves two reads from one partitioned partial index,
// fact_records_active_fact_kind_idx (fact_kind, scope_id, generation_id,
// observed_at, fact_id) WHERE is_tombstone = FALSE AND domain_family IN (...)
// (rebuilt in migrations 018-028, #13789). Leading on fact_kind keeps
// PostgreSQL 18 btcostestimate from treating every partition leaf as
// correlation=1.0 and preserves MergeAppend keyset order on the 8-family
// fallback, while keeping domain_family IN (all 8 families) in the partial
// predicate prevents legacy queries without a domain_family filter from
// picking this index over narrower partial expression indexes under stale
// statistics:
//
//   - ListFactsByKind reads one scope generation, the same-scope shape.
//   - ListActiveFactsByKinds reads the active generation of every scope,
//     folds delta-active scopes over their base through facts/overlay, and
//     returns the merged set: the cross-scope shape.
//
// Reader.WithSnapshot binds both reads to one overlay.Snapshot, a single
// read-only repeatable-read transaction, so every input of a rule-pack
// evaluation sees one point-in-time view and the delta-target lookup runs
// once for all of them. The snapshot-bound FactReader shares that
// transaction and Snapshot and must be called serially from one goroutine.
//
// Every statement reads one fact_kind with a baked-in single-family
// domain_family literal, so Postgres prunes fact_records to one partition at
// plan time under both custom and generic plans. Keyset pages order by the
// index columns after fact_kind, and the active-scope check is a per-row
// primary-key probe rather than a join, so the planner drives the read from
// the index in order instead of starting from the scopes. A kind with no
// registered family fails closed to all eight families.
//
// A delta-active scope is folded over its base through facts/overlay. A scope
// whose base cannot be resolved fails the whole read with
// *DeltaBaseRefusedError; the reader never returns a scope's delta rows alone.
// Every delta-active target that needs a base is verified even when the
// requested kinds have zero live rows in that scope.
//
// Every read is bounded by Env.MaxRows (default DefaultMaxRows, 100,000 rows)
// across all requested kinds and keyset pages, failing closed with
// *RowLimitExceededError rather than materializing an unbounded corpus in
// memory.
//
// The package is a storage leaf: it imports Postgres leaf helpers, the
// overlay leaf, facts, and telemetry, never the storage/postgres root or an
// upward runtime package.
package reader
