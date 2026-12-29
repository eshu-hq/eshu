// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package control owns the workflow control plane of the Postgres storage
// layer: the WorkflowControlStore and every statement it issues.
//
// The store creates workflow runs and their work items, claims and
// heartbeats the items, enforces claim pacing and quota floors, advances
// scanner discovery and target admission, reconciles run and collector
// instance state, retires never-claimed work, and expires stale runs. It
// also answers the coordinator-state, family queue-depth, fairness,
// claim-statistics, and source-backpressure consults the coordinator loop
// and the status readers run against the same control tables.
//
// Helpers shared with the root package — collector-instance projection
// derivation, reducer claim-readiness SQL, claim validation, and the
// source-pacing latch and signal fragments — live in internal/pgshared so
// neither package imports the other. The root package re-exports the store
// under compatibility aliases until external callers move to this import.
package control
