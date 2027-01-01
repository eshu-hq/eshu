// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package intents persists shared projection intents, partition leases,
// bounded-unit acceptance rows, same-generation repo-dependency replacements,
// and unroutable intent quarantine rows in PostgreSQL.
//
// SharedIntentStore owns reads, batched multi-row upserts, completion marking
// (including monotonic projection_epoch stamping and idle stale-epoch reopen
// for repo_dependency upgrades), shortfall anchoring, completion-history and
// refresh-fence queries, first-projection and superseded/absent/covered-successor
// generation probes, and locked-write-batch partition lease claim and release
// over shared_projection_intents and shared_projection_partition_leases.
//
// SharedProjectionAcceptanceStore owns advance-only bounded-unit acceptance
// upserts, single-key and batched UNNEST lookups, and planner-estimated row
// counts over shared_projection_acceptance.
//
// SharedIntentAcceptanceWriter atomically persists shared projection intents
// together with their bounded-unit acceptance rows (and, for repo-dependency
// generations, transactional same-generation replace with sorted advisory
// repository locks, claimant fencing, stale-row pruning, retract reopening,
// and relationship candidate/resolved persistence).
//
// SharedProjectionUnroutableIntentStore durably records shared projection
// intents that canonical edge writes could not route in
// shared_projection_unroutable_intents using idempotent ON CONFLICT DO NOTHING
// batches.
//
// All database access stays on lower-layer contracts (postgres/db,
// postgres/lock, postgres/array, postgres/internal/pgshared, and
// internal/contract/*). This package never imports the postgres root package.
package intents
