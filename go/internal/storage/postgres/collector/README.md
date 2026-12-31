<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/collector

Postgres persistence for collector evidence summary materialization, collector
generation dead letters, and collector terminal-failure acknowledgements and
discovery listings.

## Ownership

- `CollectorEvidenceSummaryStore` (`evidence_summary.go`): maintains
  `collector_evidence_summary` and its singleton watermarks
  (`collector_evidence_summary_materialization`,
  `collector_evidence_summary_full_materialization`) through atomic full
  resweeps (`RebuildAllCollectorEvidence`) and dirty-scope incremental
  refreshes (`RefreshChangedCollectorEvidence`).
- `CollectorGenerationDeadLetterStore` (`generation_dead_letter.go`): records
  bounded generation commit failures in `collector_generation_dead_letters`,
  transitions matching rows to `replay_requested`, and marks unresolved scope
  rows `replayed` after a later generation commits.
- `TerminalFailureAckStore` (`terminal_failure_ack.go`,
  `terminal_failure_list.go`, `terminal_failure_projected.go`): resolves,
  acknowledges, and lists operator terminal-failure acknowledgements in
  `collector_terminal_failure_acknowledgements` and pages unresolved per-scope
  terminal failures. `NewProjectedTerminalFailureAckStore` reads the migration
  367 `collector_instances` projection columns rather than `configuration`;
  see [`terminal-failure-acknowledgement.md`](terminal-failure-acknowledgement.md).

## Dependencies

Depends on `db`, `facts/payload`, `freshness/links`, `internal/pgshared`,
`scalars`, `status/store`, `contract/collector`, and `status/collector`.
Never imports root `storage/postgres`.

## Telemetry

This leaf package executes SQL through the caller-supplied `db.ExecQueryer` and
`db.Beginner` handles (wrapped with `InstrumentedDB` in runtime wiring); higher
layers record maintainer gate/resweep metrics and
`eshu_dp_collector_terminal_failure_acknowledgements_total`.

## Gotchas / invariants

- `rebuildCollectorEvidenceSummarySQL` and
  `refreshChangedCollectorEvidenceSummarySQL` share
  `collectorEvidenceRecomputeCTEs` and `pgshared.ActiveCollectorScopesCTE` so
  writer and reader active-scope definitions cannot drift; the incremental
  delete-not-in-`computed` step is restricted to `dirty_scopes` so quiet scopes
  keep their rows and `xmin`.
- `NewProjectedTerminalFailureAckStore` never names
  `collector_instances.configuration` and fails closed with
  `CollectorInstanceProjectionNotCurrentError` (`ErrCollectorInstanceProjectionNotCurrent`)
  on any enabled, live instance whose `projection_current` flag is not `TRUE`
  (or any hosted-sensitive acknowledgement whose instance row is not current).
- `terminal-failure-acknowledgement.md` is a lockstep test input
  (`TestProjectedInstanceQueryMatchesTheDocumentedReference` pins its SQL blocks
  byte-for-byte).
