// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package store owns the operator status read surface of the Postgres
// storage layer: [StatusStore], [LiveActivityStore], and
// [StatusSummaryReader], plus every statement they issue.
//
// StatusStore composes the raw status snapshot from bounded aggregate
// reads (scope and generation activity, active work, producer activity,
// collector evidence and generation dead letters, AWS scan status,
// registry and selection counts, Terraform-state admin evidence, and the
// workflow coordinator snapshot with its backpressure, source-pacing,
// and terminal-failure sections), answers the generation lifecycle
// drilldown, computes repository- and service-scope changed-since
// deltas (including the changed-since link-ledger read), and checks
// status readiness against the migration receipts. LiveActivityStore
// serves the bounded live-activity page behind the operations board.
// StatusSummaryReader is the process-wide stored-summary reader the
// snapshot consults before running a live statement.
//
// Status and queue writes elsewhere are retry-safe by design; these
// readers are read-only and must stay that way. Status readers include
// pending shared-projection intents and lease-only active
// shared-projection lanes in domain backlog aggregates, exclude
// unleased reducer and projector rows on inactive generations from live
// readiness while preserving durable audit rows, and exclude pending
// workflow work items belonging to disabled/non-claiming/deactivated
// collector instances or past the 7-day abandoned-pending window.
//
// Helpers shared with the root package — the active fact-work-item CTE
// family, the active collector scopes CTE, and the retention hash —
// live in internal/pgshared so neither package imports the other.
// Callers import this package directly; root storage/postgres keeps no
// compatibility aliases.
package store
