// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collectorcursor persists generic per-scope collector cursors in
// PostgreSQL (`collector_scope_cursors`, migration 556).
//
// Each row is keyed by (collector_instance_id, collector_kind, scope_id) and
// protected by an explicit monotonic cas_version fence so non-Git satellite
// collectors can safely persist opaque conditional-polling tokens (HTTP ETags,
// Terraform state serials, registry digests, Kubernetes resourceVersion
// checkpoints, and bounded string metadata) without requiring a total integer
// order on cursor values.
//
// Reads (`Store.GetCursor`) return (Cursor{}, false, nil) when no cursor has
// been stored yet and wrap database errors without fabricating an empty cursor.
// Writes (`CompareAndAdvance` and `TouchUnchanged`) execute through
// `db.Executor` (`ExecContext` + `RowsAffected()`), matching
// `collector.CommitExecutor` without widening that interface so cursor updates
// run inside an open ingestion or claim-fenced unchanged transaction.
//
// On a stale `expectedVersion`, writes affect zero rows and return
// `*CASConflictError`, which wraps `ErrCASConflict` and implements
// `TerminalFailure() bool { return false }` so retryable commit failures keep
// their standard `commit_failure` classification. `TouchUnchanged` verifies
// `cas_version = $expected` without incrementing `cas_version` so benign
// unchanged checks never collide with concurrent advancing claims.
//
// This package must not import the parent postgres package.
package collectorcursor
