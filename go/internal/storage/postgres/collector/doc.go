// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector owns Postgres persistence for collector readiness summary
// materialization, collector generation commit dead letters, and operator
// acknowledgements and per-scope listings of collector terminal failures:
//
//   - [CollectorEvidenceSummaryStore] reconciles `collector_evidence_summary`
//     via full atomic resweeps ([CollectorEvidenceSummaryStore.RebuildAllCollectorEvidence])
//     and dirty-scope incremental refreshes ([CollectorEvidenceSummaryStore.RefreshChangedCollectorEvidence]),
//     advancing monotonic `collector_evidence_summary_materialization` and
//     `collector_evidence_summary_full_materialization` watermarks.
//   - [CollectorGenerationDeadLetterStore] records bounded generation commit
//     failures in `collector_generation_dead_letters`, marks rows for
//     source-level replay, and completes replay on subsequent scope commits.
//   - [TerminalFailureAckStore] ([NewTerminalFailureAckStore] and
//     [NewProjectedTerminalFailureAckStore]) resolves, records, and lists
//     operator terminal-failure acknowledgements and per-scope unresolved
//     terminal failures, failing closed with
//     [CollectorInstanceProjectionNotCurrentError] when the migration 367
//     `collector_instances` projection is not current.
//
// This package never imports root `storage/postgres`.
package collector
