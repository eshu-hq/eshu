// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reachability implements the Go reachability derived-target family
// planner for scope.CollectorScannerWorker on top of derivedplanner.Service
// and the versioned workflow.v1 claim plane.
//
// It decodes component-activation scanner_worker instances carrying
// derive_from_go_modules (skipping non-Go-reachability and static
// scanner_worker instances cleanly), reads one bounded rotation page of git
// repositories from core PostgreSQL without querying workflow_runs, plans
// work items through internal/coordinator/reachability, and hands the
// resulting PlannedRun to derivedplanner.Service for replay-safe open-run
// deduplication and workflow.v1 admission.
//
// Commit-skew stale-evidence fencing is intentionally NOT performed in this
// planner loop: it lives in the core ingest/projection lifecycle
// (internal/storage/postgres/gomodules.StaleEvidenceLifecycleFencer wired in
// cmd/ingester and cmd/projector).
package reachability
