// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coordinator is a documentation-only namespace for the
// coordinator helper packages that live core packages still import after
// the in-tree workflow-coordinator service moved to the eshu-workflow
// satellite (#8875).
//
// The reconcile, scheduling, admission, and reap loops that this package
// used to run now live in the satellite. What remains in tree is the
// small set of child packages with live core callers: aws/freshness and
// gcp/freshness (webhook freshness trigger types used by webhook intake,
// the freshness stores, and the extension host), gcp (shared GCP scope
// parsing), schedule (collector schedule and owned-target helpers used
// by the Postgres stores), component/activation (the generic component
// activation document contract), and the pure planner packages that
// core storage and collector tests still exercise directly (cicd/run,
// egress, planner/contract, planner/component/extension, reachability,
// security/alert, and vulnerability). Those planners produce workflow
// rows only; they open no provider connections, and no in-tree service
// schedules them.
package coordinator
