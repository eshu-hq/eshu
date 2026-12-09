// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collectors reads aggregate collector fleet readiness counts from
// PostgreSQL without exposing per-instance identifiers or scanning
// fact_records.
//
// CollectorReadinessSummarySQL is the single read-only SQL statement executed
// by SummaryStore.SummarizeReadiness. It aggregates collector_instances rows
// into total, disabled, degraded, live, and zero_observations buckets by left
// joining distinct (collector_kind, collector_instance_id) pairs that have a
// failed_terminal row in workflow_work_items. Disabled instances (enabled =
// false or deactivated_at IS NOT NULL) take precedence over degraded, live,
// and zero_observations.
//
// NewSummaryStore returns nil when reader is nil. SummarizeReadiness returns an
// error on a nil receiver or nil reader, closes the returned db.Rows before
// returning, and wraps query, scan, and iteration errors with %w.
//
// The package depends only on storage/postgres/db and never on the parent
// postgres package.
package collectors
