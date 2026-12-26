// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package freshness defines the host-owned Kubernetes watch checkpoint and
// bounded watch-delta coalescing contract.
//
// Kubernetes resourceVersion tokens are strictly opaque strings: this package
// never compares resourceVersion values lexicographically or parses them as
// integers for ordering. CoalesceWatchDeltas processes watch events in stream
// arrival order keyed by object UID, lets deleted tombstones supersede prior
// added/modified events, tracks LatestResourceVersion from the last non-empty
// event or bookmark, and fails safe to ReconciliationModeFullRelist with
// RequiresFullRelist=true and Events=nil on 410 Gone (watchExpired), empty
// resourceVersion, missing UID on non-bookmark events, post-delete re-add or
// post-delete mutation of the same UID, distinct UIDs exceeding
// MaxCoalescedWatchDeltas (256), zero LastFullReconcileAt, or elapsed time
// since LastFullReconcileAt reaching MaxDeltaAge (default 1h).
//
// WatchCheckpoint maps bidirectionally to ScopeCursorSnapshot (mirroring
// collector_scope_cursors fields without importing Postgres packages) while
// enforcing all collector_scope_cursors byte and metadata bounds.
package freshness
