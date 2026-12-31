// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fenced is the shared write machinery for Postgres current-state
// read models that follow the #12257 write contract with the #12769
// generation-aware fence.
//
// A [Table] describes one read-model table: its primary-key columns
// (scope_id first) and its written columns, each fed from one UNNEST text[]
// parameter and converted by its [ColumnType]. [Table.UpsertSQL] renders one
// batched upsert whose ON CONFLICT WHERE clause is [WinsSQL]: within one
// generation the higher fencing_token wins, then the later observed_at;
// across generations the later observed_at wins, then the higher token, then
// the bytewise greater generation_id (COLLATE "C"). An equal fence within one
// generation converges, so retries and replays are idempotent. Fence.After
// (via [Fence]) is the same rule in Go. [Table.DeleteSQL] renders the
// fenced tombstone delete.
//
// [ScopeTx] runs one write inside a transaction that holds the
// (lock key, scope) advisory lock and skips the write whole when the scope's
// active generation moved on. Each transaction takes exactly one advisory
// lock, so writers cannot form a lock-order cycle. [ExecUpserts] and
// [ExecDeletes] bound every statement to [BatchSize] rows.
//
// Each row binds its own fact's generation (Fence.OrGeneration), so a
// retained fact from an older generation never freezes a newer generation's
// row. This package owns no table: callers in storage/postgres/<domain>/
// readmodel declare their tables and row encodings.
package fenced
