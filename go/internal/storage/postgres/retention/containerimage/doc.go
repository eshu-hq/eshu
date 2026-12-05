// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package containerimageretention removes unreferenced container-image
// identity support sets and their child support rows in small, wait-free
// committed batches (#12152). It is the `retention/containerimage/` leaf of
// storage/postgres.
//
// A support set is eligible for deletion only when all three hold:
//
//  1. created_at is strictly older than now() - GraceWindow (default 1 hour),
//  2. no container_image_identity_scope_state row references it as active_set_id,
//  3. no container_image_identity_scope_state row references it as last_set_id.
//
// Protecting both active_set_id and last_set_id preserves post-activation
// semantic-diff baselines and warning-held prior support loads (which read
// last_set_id while active_set_id is NULL). Migration 425 adds the partial
// btree on (last_set_id, scope_id) WHERE last_set_id IS NOT NULL so both
// anti-joins stay index-backed.
//
// [TakeCensus] lists unreferenced support sets older than the grace window in
// one read-only transaction under a local statement_timeout; the list saturates
// at [CensusListLimit]. [Sweep] runs the census and, only when
// [Options.Deletes] holds (off by default), deletes child
// container_image_identity_supports rows in bounded transactions of at most
// [BatchRows] (10,000) rows before deleting empty
// container_image_identity_support_sets rows, bounded by [DefaultRowCap] and
// an optional deadline.
//
// Every batch transaction is wait-free on row locks: it sets a transaction-local
// 500 ms lock_timeout (never zero; bounds only relation-level locks such as
// DDL), takes per-set transaction advisory try-locks under [LockClass] (12152),
// classifies and locks eligible support-set rows FOR UPDATE SKIP LOCKED, picks
// up to [BatchRows] child rows FOR UPDATE SKIP LOCKED inside a materialized CTE
// with write-time NOT EXISTS(active_set_id) AND NOT EXISTS(last_set_id) AND
// grace-window rechecks, and deletes empty parent support-set rows last inside
// a materialized CTE FOR UPDATE SKIP LOCKED with the same write-time guards
// plus NOT EXISTS(child supports).
//
// This package must not import the parent postgres package.
package containerimageretention
