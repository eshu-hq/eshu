// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reconciliation implements the Postgres persistence store for the
// reducer-maintained security_alert_reconciliations_current read model
// (migration 004_security_alert_reconciliations_current.sql,
// eshu-hq/eshu-api#937).
//
// Writes run inside a single-scope transaction serialized by a per-scope
// PostgreSQL advisory lock (pg_advisory_xact_lock), verify
// ingestion_scopes.active_generation_id inside the lock so late retries of
// superseded generations never resurrect stale rows, batch-upsert rows via
// UNNEST in bounded 500-row chunks, and prune superseded generations
// (generation_id <> $2) for the active generation without touching sibling
// partitions of the same (scope_id, generation_id).
package reconciliation
