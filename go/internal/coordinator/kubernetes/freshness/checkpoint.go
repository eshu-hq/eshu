// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

type indexedWatchEvent struct {
	event WatchDeltaEvent
	order int
}

// CoalesceWatchDeltas coalesces a Kubernetes watch window in stream arrival
// order keyed by object UID without ever comparing opaque resourceVersion
// strings lexicographically or parsing them as integers.
//
// It returns an error for invalid caller inputs (zero now, invalid checkpoint
// identity/bounds, unsupported event action, mismatched GVR/namespace, or
// malformed resourceVersion bytes). It fails safe to RequiresFullRelist=true
// with Mode=ReconciliationModeFullRelist, Events=nil, and an empty
// LatestResourceVersion on watchExpired (410 Gone), empty checkpoint or event
// ResourceVersion, zero LastFullReconcileAt, elapsed age >= MaxDeltaAge,
// missing UID on non-bookmark events, anomalous post-delete re-add or mutation
// of the same UID, or more than MaxCoalescedWatchDeltas (256) distinct UIDs.
func CoalesceWatchDeltas(
	checkpoint WatchCheckpoint,
	events []WatchDeltaEvent,
	now time.Time,
	watchExpired bool,
) (WatchDeltaBatch, error) {
	if now.IsZero() {
		return WatchDeltaBatch{}, fmt.Errorf("kubernetes freshness: now must not be zero")
	}
	cp := checkpoint.normalized()
	if err := cp.Validate(); err != nil {
		return WatchDeltaBatch{}, err
	}
	nowUTC := now.UTC()

	// Validate structural integrity of all events before deciding any fallback
	// so malformed inputs never hide behind a relist directive.
	normalizedEvents := make([]WatchDeltaEvent, len(events))
	for i, raw := range events {
		ev := raw.normalized()
		if !ev.Action.Valid() {
			return WatchDeltaBatch{}, fmt.Errorf("kubernetes freshness event[%d]: unsupported watch action %q", i, ev.Action)
		}
		if ev.GVR != "" && ev.GVR != cp.GroupVersionResource {
			return WatchDeltaBatch{}, fmt.Errorf("kubernetes freshness event[%d]: mismatched gvr %q (checkpoint %q)", i, ev.GVR, cp.GroupVersionResource)
		}
		if cp.Namespace != "" && ev.Namespace != "" && ev.Namespace != cp.Namespace {
			return WatchDeltaBatch{}, fmt.Errorf("kubernetes freshness event[%d]: mismatched namespace %q (checkpoint %q)", i, ev.Namespace, cp.Namespace)
		}
		if err := validateResourceVersionFormat(ev.ResourceVersion); err != nil {
			return WatchDeltaBatch{}, fmt.Errorf("kubernetes freshness event[%d]: %w", i, err)
		}
		if ev.GVR == "" {
			ev.GVR = cp.GroupVersionResource
		}
		if ev.Namespace == "" && cp.Namespace != "" {
			ev.Namespace = cp.Namespace
		}
		normalizedEvents[i] = ev
	}

	fullRelist := func(reason string) WatchDeltaBatch {
		reset := cp
		reset.ResourceVersion = ""
		reset.MaxDeltaAge = cp.EffectiveMaxDeltaAge()
		return WatchDeltaBatch{
			Checkpoint:            cp,
			NextCheckpoint:        reset,
			Mode:                  ReconciliationModeFullRelist,
			RequiresFullRelist:    true,
			FullRelistReason:      reason,
			LatestResourceVersion: "",
			Events:                nil,
			RawEventCount:         len(normalizedEvents),
		}
	}

	if watchExpired {
		return fullRelist("watch_expired"), nil
	}
	if cp.ResourceVersion == "" {
		return fullRelist("empty_resource_version"), nil
	}
	if cp.LastFullReconcileAt.IsZero() {
		return fullRelist("missing_last_full_reconcile_at"), nil
	}
	if nowUTC.Sub(cp.LastFullReconcileAt) >= cp.EffectiveMaxDeltaAge() {
		return fullRelist("max_delta_age_exceeded"), nil
	}

	latestRV := cp.ResourceVersion
	latestBookmarkAt := cp.BookmarkAt
	bookmarkCount := 0
	byUID := make(map[string]indexedWatchEvent, min(len(normalizedEvents), MaxCoalescedWatchDeltas))

	for i, ev := range normalizedEvents {
		if ev.ResourceVersion == "" {
			return fullRelist("empty_event_resource_version"), nil
		}
		latestRV = ev.ResourceVersion

		if ev.Action == WatchEventActionBookmark {
			bookmarkCount++
			if !ev.ObservedAt.IsZero() && ev.ObservedAt.After(latestBookmarkAt) {
				latestBookmarkAt = ev.ObservedAt
			}
			continue
		}

		if ev.UID == "" {
			return fullRelist("missing_object_uid"), nil
		}

		existing, exists := byUID[ev.UID]
		if !exists {
			if len(byUID) >= MaxCoalescedWatchDeltas {
				return fullRelist("watch_delta_limit_exceeded"), nil
			}
			byUID[ev.UID] = indexedWatchEvent{event: ev, order: i}
			continue
		}

		if existing.event.Action == WatchEventActionDeleted {
			switch ev.Action {
			case WatchEventActionAdded:
				return fullRelist("post_delete_readd"), nil
			case WatchEventActionModified:
				return fullRelist("post_delete_modify"), nil
			case WatchEventActionDeleted:
				byUID[ev.UID] = indexedWatchEvent{event: ev, order: i}
			case WatchEventActionBookmark:
				// Bookmarks are handled earlier in the loop and never carry an object UID.
			}
			continue
		}

		// Watch stream arrival order: later event supersedes earlier, and a
		// deleted tombstone supersedes prior added/modified events.
		byUID[ev.UID] = indexedWatchEvent{event: ev, order: i}
	}

	ordered := make([]indexedWatchEvent, 0, len(byUID))
	for _, entry := range byUID {
		ordered = append(ordered, entry)
	}
	slices.SortFunc(ordered, func(a, b indexedWatchEvent) int {
		return cmp.Compare(a.order, b.order)
	})

	var coalesced []WatchDeltaEvent
	if len(ordered) > 0 {
		coalesced = make([]WatchDeltaEvent, len(ordered))
		for i, entry := range ordered {
			coalesced[i] = entry.event
		}
	}

	next := cp
	next.ResourceVersion = latestRV
	next.BookmarkAt = latestBookmarkAt
	next.MaxDeltaAge = cp.EffectiveMaxDeltaAge()

	return WatchDeltaBatch{
		Checkpoint:            cp,
		NextCheckpoint:        next,
		Mode:                  ReconciliationModeWatchDelta,
		RequiresFullRelist:    false,
		LatestResourceVersion: latestRV,
		Events:                coalesced,
		RawEventCount:         len(normalizedEvents),
		BookmarkCount:         bookmarkCount,
	}, nil
}

// ToScopeCursorSnapshot converts a WatchCheckpoint into a bounded
// ScopeCursorSnapshot suitable for persistence in collector_scope_cursors.
func (c WatchCheckpoint) ToScopeCursorSnapshot() (ScopeCursorSnapshot, error) {
	cp := c.normalized()
	if err := cp.Validate(); err != nil {
		return ScopeCursorSnapshot{}, err
	}
	if cp.ResourceVersion == "" {
		return ScopeCursorSnapshot{}, fmt.Errorf("kubernetes freshness: resource_version is required for scope cursor snapshot")
	}

	mode := ReconciliationModeWatchDelta
	if cp.LastFullReconcileAt.IsZero() {
		mode = ReconciliationModeFullRelist
	}

	metadata := map[string]string{
		metadataKeyGVR:         cp.GroupVersionResource,
		metadataKeyNamespace:   cp.Namespace,
		metadataKeyMode:        string(mode),
		metadataKeyMaxDeltaAge: cp.EffectiveMaxDeltaAge().String(),
	}
	if !cp.LastFullReconcileAt.IsZero() {
		metadata[metadataKeyLastFullReconcileAt] = cp.LastFullReconcileAt.Format(time.RFC3339Nano)
	}

	var watermarkAt *time.Time
	if !cp.BookmarkAt.IsZero() {
		bm := cp.BookmarkAt.UTC()
		watermarkAt = &bm
	}

	snapshot := ScopeCursorSnapshot{
		ScopeID:     cp.ClusterScopeID,
		CursorValue: cp.ResourceVersion,
		Serial:      cp.ResourceVersion,
		WatermarkAt: watermarkAt,
		Metadata:    metadata,
	}
	if err := snapshot.Validate(); err != nil {
		return ScopeCursorSnapshot{}, err
	}
	return snapshot, nil
}

// WatchCheckpointFromScopeCursor reconstructs and validates a WatchCheckpoint
// from a collector_scope_cursors snapshot.
func WatchCheckpointFromScopeCursor(snapshot ScopeCursorSnapshot) (WatchCheckpoint, error) {
	if err := snapshot.Validate(); err != nil {
		return WatchCheckpoint{}, err
	}

	cursorRV := strings.TrimSpace(snapshot.CursorValue)
	serialRV := strings.TrimSpace(snapshot.Serial)
	if cursorRV != "" && serialRV != "" && cursorRV != serialRV {
		return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: cursor_value and serial disagree")
	}
	rv := cursorRV
	if rv == "" {
		rv = serialRV
	}
	if rv == "" {
		return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: scope cursor snapshot is missing resource_version")
	}
	if err := validateResourceVersionFormat(rv); err != nil {
		return WatchCheckpoint{}, err
	}

	gvr := strings.TrimSpace(snapshot.Metadata[metadataKeyGVR])
	if gvr == "" {
		return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: scope cursor metadata is missing %q", metadataKeyGVR)
	}

	var lastFullReconcileAt time.Time
	if rawFull := strings.TrimSpace(snapshot.Metadata[metadataKeyLastFullReconcileAt]); rawFull != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawFull)
		if err != nil {
			return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: parse %s: %w", metadataKeyLastFullReconcileAt, err)
		}
		lastFullReconcileAt = parsed.UTC()
	}

	maxDeltaAge := DefaultMaxDeltaAge
	if rawAge := strings.TrimSpace(snapshot.Metadata[metadataKeyMaxDeltaAge]); rawAge != "" {
		parsed, err := time.ParseDuration(rawAge)
		if err != nil {
			return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: parse %s: %w", metadataKeyMaxDeltaAge, err)
		}
		if parsed <= 0 {
			return WatchCheckpoint{}, fmt.Errorf("kubernetes freshness: %s must be positive", metadataKeyMaxDeltaAge)
		}
		maxDeltaAge = parsed
	}

	var bookmarkAt time.Time
	if snapshot.WatermarkAt != nil && !snapshot.WatermarkAt.IsZero() {
		bookmarkAt = snapshot.WatermarkAt.UTC()
	}

	cp := WatchCheckpoint{
		ClusterScopeID:       strings.TrimSpace(snapshot.ScopeID),
		Namespace:            strings.TrimSpace(snapshot.Metadata[metadataKeyNamespace]),
		GroupVersionResource: gvr,
		ResourceVersion:      rv,
		BookmarkAt:           bookmarkAt,
		LastFullReconcileAt:  lastFullReconcileAt,
		MaxDeltaAge:          maxDeltaAge,
	}
	if err := cp.Validate(); err != nil {
		return WatchCheckpoint{}, err
	}
	return cp.normalized(), nil
}
