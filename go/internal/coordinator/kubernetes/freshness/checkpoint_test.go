// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func baseCheckpoint(now time.Time) WatchCheckpoint {
	return WatchCheckpoint{
		ClusterScopeID:       "k8s:prod-us-east-1",
		Namespace:            "payments",
		GroupVersionResource: "apps/v1/deployments",
		ResourceVersion:      "8",
		BookmarkAt:           now.Add(-5 * time.Minute),
		LastFullReconcileAt:  now.Add(-15 * time.Minute),
		MaxDeltaAge:          DefaultMaxDeltaAge,
	}
}

func TestCoalesceWatchDeltasOpaqueStreamOrderNineFollowedByTen(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
	cp := baseCheckpoint(now)

	// "9" > "10" lexicographically, and opaque non-numeric tokens have no
	// integer order. Stream arrival order MUST govern coalescing.
	events := []WatchDeltaEvent{
		{
			Action:          WatchEventActionAdded,
			UID:             "uid-1",
			Name:            "checkout",
			ResourceVersion: "9",
			ObservedAt:      now.Add(-3 * time.Second),
		},
		{
			Action:          WatchEventActionModified,
			UID:             "uid-1",
			Name:            "checkout",
			ResourceVersion: "10",
			ObservedAt:      now.Add(-2 * time.Second),
		},
		{
			Action:          WatchEventActionAdded,
			UID:             "uid-2",
			Name:            "ledger",
			ResourceVersion: "opaque-token-z",
			ObservedAt:      now.Add(-1 * time.Second),
		},
		{
			Action:          WatchEventActionModified,
			UID:             "uid-2",
			Name:            "ledger",
			ResourceVersion: "opaque-token-a",
			ObservedAt:      now,
		},
	}

	batch, err := CoalesceWatchDeltas(cp, events, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas() error = %v, want nil", err)
	}
	if batch.RequiresFullRelist {
		t.Fatalf("RequiresFullRelist = true (reason=%q), want false", batch.FullRelistReason)
	}
	if batch.Mode != ReconciliationModeWatchDelta {
		t.Fatalf("Mode = %q, want %q", batch.Mode, ReconciliationModeWatchDelta)
	}
	if batch.LatestResourceVersion != "opaque-token-a" {
		t.Fatalf("LatestResourceVersion = %q, want %q", batch.LatestResourceVersion, "opaque-token-a")
	}
	if batch.NextCheckpoint.ResourceVersion != "opaque-token-a" {
		t.Fatalf("NextCheckpoint.ResourceVersion = %q, want %q", batch.NextCheckpoint.ResourceVersion, "opaque-token-a")
	}
	if len(batch.Events) != 2 {
		t.Fatalf("len(Events) = %d, want 2", len(batch.Events))
	}
	if batch.Events[0].UID != "uid-1" || batch.Events[0].Action != WatchEventActionModified || batch.Events[0].ResourceVersion != "10" {
		t.Fatalf("Events[0] = %+v, want uid-1 modified RV 10", batch.Events[0])
	}
	if batch.Events[1].UID != "uid-2" || batch.Events[1].Action != WatchEventActionModified || batch.Events[1].ResourceVersion != "opaque-token-a" {
		t.Fatalf("Events[1] = %+v, want uid-2 modified RV opaque-token-a", batch.Events[1])
	}
}

func TestCoalesceWatchDeltasTombstoneDominanceAndBookmarks(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
	cp := baseCheckpoint(now)
	bookmarkTime := now.Add(-1 * time.Second)

	events := []WatchDeltaEvent{
		{Action: WatchEventActionAdded, UID: "uid-1", Name: "api", ResourceVersion: "9", ObservedAt: now.Add(-4 * time.Second)},
		{Action: WatchEventActionModified, UID: "uid-1", Name: "api", ResourceVersion: "10", ObservedAt: now.Add(-3 * time.Second)},
		{Action: WatchEventActionDeleted, UID: "uid-1", Name: "api", ResourceVersion: "11", ObservedAt: now.Add(-2 * time.Second)},
		{Action: WatchEventActionBookmark, ResourceVersion: "12", ObservedAt: bookmarkTime},
	}

	batch, err := CoalesceWatchDeltas(cp, events, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas() error = %v, want nil", err)
	}
	if batch.RequiresFullRelist {
		t.Fatalf("RequiresFullRelist = true (reason=%q), want false", batch.FullRelistReason)
	}
	if batch.BookmarkCount != 1 {
		t.Fatalf("BookmarkCount = %d, want 1", batch.BookmarkCount)
	}
	if batch.LatestResourceVersion != "12" {
		t.Fatalf("LatestResourceVersion = %q, want 12", batch.LatestResourceVersion)
	}
	if !batch.NextCheckpoint.BookmarkAt.Equal(bookmarkTime) {
		t.Fatalf("NextCheckpoint.BookmarkAt = %s, want %s", batch.NextCheckpoint.BookmarkAt, bookmarkTime)
	}
	if len(batch.Events) != 1 || batch.Events[0].Action != WatchEventActionDeleted || batch.Events[0].ResourceVersion != "11" {
		t.Fatalf("Events = %+v, want single deleted tombstone at RV 11", batch.Events)
	}

	// Bookmark-only window produces zero delta events while advancing RV cleanly.
	bmOnly, err := CoalesceWatchDeltas(cp, []WatchDeltaEvent{
		{Action: WatchEventActionBookmark, ResourceVersion: "99", ObservedAt: now},
	}, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas(bookmark only) error = %v, want nil", err)
	}
	if bmOnly.RequiresFullRelist || len(bmOnly.Events) != 0 || bmOnly.LatestResourceVersion != "99" {
		t.Fatalf("bookmark-only batch = %+v, want no relist, 0 events, RV 99", bmOnly)
	}
}

func TestCoalesceWatchDeltasFailSafeConditions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		checkpoint   WatchCheckpoint
		events       []WatchDeltaEvent
		watchExpired bool
		wantReason   string
	}{
		{
			name:         "410 Gone watch expired",
			checkpoint:   baseCheckpoint(now),
			events:       []WatchDeltaEvent{{Action: WatchEventActionAdded, UID: "uid-1", ResourceVersion: "9"}},
			watchExpired: true,
			wantReason:   "watch_expired",
		},
		{
			name: "empty checkpoint resourceVersion",
			checkpoint: func() WatchCheckpoint {
				cp := baseCheckpoint(now)
				cp.ResourceVersion = ""
				return cp
			}(),
			events:     nil,
			wantReason: "empty_resource_version",
		},
		{
			name: "zero LastFullReconcileAt",
			checkpoint: func() WatchCheckpoint {
				cp := baseCheckpoint(now)
				cp.LastFullReconcileAt = time.Time{}
				return cp
			}(),
			events:     nil,
			wantReason: "missing_last_full_reconcile_at",
		},
		{
			name: "exact MaxDeltaAge boundary triggers full relist",
			checkpoint: func() WatchCheckpoint {
				cp := baseCheckpoint(now)
				cp.LastFullReconcileAt = now.Add(-DefaultMaxDeltaAge)
				return cp
			}(),
			events:     nil,
			wantReason: "max_delta_age_exceeded",
		},
		{
			name: "past MaxDeltaAge triggers full relist",
			checkpoint: func() WatchCheckpoint {
				cp := baseCheckpoint(now)
				cp.MaxDeltaAge = 30 * time.Minute
				cp.LastFullReconcileAt = now.Add(-31 * time.Minute)
				return cp
			}(),
			events:     nil,
			wantReason: "max_delta_age_exceeded",
		},
		{
			name:       "empty event resourceVersion",
			checkpoint: baseCheckpoint(now),
			events: []WatchDeltaEvent{
				{Action: WatchEventActionAdded, UID: "uid-1", ResourceVersion: ""},
			},
			wantReason: "empty_event_resource_version",
		},
		{
			name:       "missing UID on non-bookmark event",
			checkpoint: baseCheckpoint(now),
			events: []WatchDeltaEvent{
				{Action: WatchEventActionModified, UID: "", ResourceVersion: "10"},
			},
			wantReason: "missing_object_uid",
		},
		{
			name:       "anomalous post-delete re-add of same UID",
			checkpoint: baseCheckpoint(now),
			events: []WatchDeltaEvent{
				{Action: WatchEventActionDeleted, UID: "uid-1", ResourceVersion: "9"},
				{Action: WatchEventActionAdded, UID: "uid-1", ResourceVersion: "10"},
			},
			wantReason: "post_delete_readd",
		},
		{
			name:       "anomalous post-delete modify of same UID",
			checkpoint: baseCheckpoint(now),
			events: []WatchDeltaEvent{
				{Action: WatchEventActionDeleted, UID: "uid-1", ResourceVersion: "9"},
				{Action: WatchEventActionModified, UID: "uid-1", ResourceVersion: "10"},
			},
			wantReason: "post_delete_modify",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			batch, err := CoalesceWatchDeltas(tt.checkpoint, tt.events, now, tt.watchExpired)
			if err != nil {
				t.Fatalf("CoalesceWatchDeltas() error = %v, want nil", err)
			}
			if !batch.RequiresFullRelist {
				t.Fatal("RequiresFullRelist = false, want true")
			}
			if batch.Mode != ReconciliationModeFullRelist {
				t.Fatalf("Mode = %q, want %q", batch.Mode, ReconciliationModeFullRelist)
			}
			if batch.Events != nil {
				t.Fatalf("Events = %+v, want nil on full relist", batch.Events)
			}
			if batch.LatestResourceVersion != "" {
				t.Fatalf("LatestResourceVersion = %q, want empty on full relist", batch.LatestResourceVersion)
			}
			if batch.NextCheckpoint.ResourceVersion != "" {
				t.Fatalf("NextCheckpoint.ResourceVersion = %q, want empty on full relist", batch.NextCheckpoint.ResourceVersion)
			}
			if batch.FullRelistReason != tt.wantReason {
				t.Fatalf("FullRelistReason = %q, want %q", batch.FullRelistReason, tt.wantReason)
			}
		})
	}
}

func TestCoalesceWatchDeltasCapBoundary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
	cp := baseCheckpoint(now)

	exact := make([]WatchDeltaEvent, 0, MaxCoalescedWatchDeltas)
	for i := range MaxCoalescedWatchDeltas {
		exact = append(exact, WatchDeltaEvent{
			Action:          WatchEventActionAdded,
			UID:             fmt.Sprintf("uid-%03d", i),
			Name:            fmt.Sprintf("dep-%03d", i),
			ResourceVersion: fmt.Sprintf("rv-%d", i+10),
			ObservedAt:      now,
		})
	}
	batch, err := CoalesceWatchDeltas(cp, exact, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas(256) error = %v, want nil", err)
	}
	if batch.RequiresFullRelist || len(batch.Events) != MaxCoalescedWatchDeltas {
		t.Fatalf("batch at cap = {RequiresFullRelist:%v, len:%d}, want false and %d", batch.RequiresFullRelist, len(batch.Events), MaxCoalescedWatchDeltas)
	}

	// Updating an existing UID keeps distinct UIDs at 256.
	withUpdate := append(append([]WatchDeltaEvent(nil), exact...), WatchDeltaEvent{
		Action:          WatchEventActionModified,
		UID:             "uid-000",
		Name:            "dep-000",
		ResourceVersion: "rv-update",
		ObservedAt:      now,
	})
	updBatch, err := CoalesceWatchDeltas(cp, withUpdate, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas(256 + update) error = %v, want nil", err)
	}
	if updBatch.RequiresFullRelist || len(updBatch.Events) != MaxCoalescedWatchDeltas || updBatch.LatestResourceVersion != "rv-update" {
		t.Fatalf("updBatch = %+v, want no relist, 256 events, RV rv-update", updBatch)
	}

	// 257 distinct UIDs MUST fail safe to full relist with Events == nil.
	overflow := append(append([]WatchDeltaEvent(nil), exact...), WatchDeltaEvent{
		Action:          WatchEventActionAdded,
		UID:             "uid-overflow",
		Name:            "dep-overflow",
		ResourceVersion: "rv-overflow",
		ObservedAt:      now,
	})
	overflowBatch, err := CoalesceWatchDeltas(cp, overflow, now, false)
	if err != nil {
		t.Fatalf("CoalesceWatchDeltas(257) error = %v, want nil", err)
	}
	if !overflowBatch.RequiresFullRelist || overflowBatch.Events != nil || overflowBatch.Mode != ReconciliationModeFullRelist {
		t.Fatalf("overflowBatch = %+v, want RequiresFullRelist=true, Events=nil, mode=full_relist", overflowBatch)
	}
}

func TestCoalesceWatchDeltasRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
	cp := baseCheckpoint(now)

	if _, err := CoalesceWatchDeltas(cp, nil, time.Time{}, false); err == nil {
		t.Fatal("expected error for zero now")
	}
	badRVCP := cp
	badRVCP.ResourceVersion = strings.Repeat("9", MaxResourceVersionBytes+1)
	if _, err := CoalesceWatchDeltas(badRVCP, nil, now, false); err == nil {
		t.Fatal("expected error for oversized checkpoint resourceVersion")
	}
	newlineRVCP := cp
	newlineRVCP.ResourceVersion = "12\n34"
	if _, err := CoalesceWatchDeltas(newlineRVCP, nil, now, false); err == nil {
		t.Fatal("expected error for CR/LF in checkpoint resourceVersion")
	}
	if _, err := CoalesceWatchDeltas(cp, []WatchDeltaEvent{{Action: WatchEventAction("invalid"), ResourceVersion: "10"}}, now, false); err == nil {
		t.Fatal("expected error for unsupported watch event action")
	}
	if _, err := CoalesceWatchDeltas(cp, []WatchDeltaEvent{{Action: WatchEventActionAdded, GVR: "v1/pods", UID: "u1", ResourceVersion: "10"}}, now, false); err == nil {
		t.Fatal("expected error for mismatched GVR")
	}
	if _, err := CoalesceWatchDeltas(cp, []WatchDeltaEvent{{Action: WatchEventActionAdded, Namespace: "other", UID: "u1", ResourceVersion: "10"}}, now, false); err == nil {
		t.Fatal("expected error for mismatched Namespace")
	}
}

func TestWatchCheckpointScopeCursorRoundTripAndBounds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 26, 19, 0, 0, 0, time.UTC)
	orig := WatchCheckpoint{
		ClusterScopeID:       "k8s:prod-us-east-1",
		Namespace:            "payments",
		GroupVersionResource: "apps/v1/deployments",
		ResourceVersion:      "opaque-rv-1042",
		BookmarkAt:           now.Add(-2 * time.Minute),
		LastFullReconcileAt:  now.Add(-20 * time.Minute),
		MaxDeltaAge:          45 * time.Minute,
	}

	snap, err := orig.ToScopeCursorSnapshot()
	if err != nil {
		t.Fatalf("ToScopeCursorSnapshot() error = %v, want nil", err)
	}
	if snap.ScopeID != orig.ClusterScopeID {
		t.Fatalf("ScopeID = %q, want %q", snap.ScopeID, orig.ClusterScopeID)
	}
	if snap.CursorValue != orig.ResourceVersion || snap.Serial != orig.ResourceVersion {
		t.Fatalf("CursorValue=%q Serial=%q, want both %q", snap.CursorValue, snap.Serial, orig.ResourceVersion)
	}
	if snap.Metadata["gvr"] != orig.GroupVersionResource || snap.Metadata["namespace"] != orig.Namespace || snap.Metadata["mode"] != string(ReconciliationModeWatchDelta) {
		t.Fatalf("unexpected snapshot metadata: %+v", snap.Metadata)
	}

	decoded, err := WatchCheckpointFromScopeCursor(snap)
	if err != nil {
		t.Fatalf("WatchCheckpointFromScopeCursor() error = %v, want nil", err)
	}
	if decoded.ClusterScopeID != orig.ClusterScopeID ||
		decoded.Namespace != orig.Namespace ||
		decoded.GroupVersionResource != orig.GroupVersionResource ||
		decoded.ResourceVersion != orig.ResourceVersion ||
		!decoded.BookmarkAt.Equal(orig.BookmarkAt) ||
		!decoded.LastFullReconcileAt.Equal(orig.LastFullReconcileAt) ||
		decoded.MaxDeltaAge != orig.MaxDeltaAge {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, orig)
	}

	// Verify collector_scope_cursors bounds enforcement on ScopeCursorSnapshot.
	t.Run("rejects scope cursor bound violations", func(t *testing.T) {
		t.Parallel()

		tooManyMetadata := make(map[string]string, MaxScopeCursorMetadataEntries+1)
		for i := range MaxScopeCursorMetadataEntries + 1 {
			tooManyMetadata[fmt.Sprintf("k%02d", i)] = "v"
		}
		tooLargeMetadataJSON := make(map[string]string, 16)
		for i := range 16 {
			tooLargeMetadataJSON[fmt.Sprintf("key_%02d_%s", i, strings.Repeat("k", 40))] = strings.Repeat("v", 256)
		}

		cases := []struct {
			name string
			snap ScopeCursorSnapshot
		}{
			{
				name: "oversized cursor_value",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: strings.Repeat("x", MaxScopeCursorValueBytes+1), Metadata: map[string]string{"gvr": "v1/pods"}},
			},
			{
				name: "oversized serial",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Serial: strings.Repeat("x", MaxScopeCursorSerialBytes+1), Metadata: map[string]string{"gvr": "v1/pods"}},
			},
			{
				name: "oversized resourceVersion (>128B)",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: strings.Repeat("9", MaxResourceVersionBytes+1), Metadata: map[string]string{"gvr": "v1/pods"}},
			},
			{
				name: "disagreeing cursor_value and serial",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Serial: "11", Metadata: map[string]string{"gvr": "v1/pods"}},
			},
			{
				name: "too many metadata entries",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Metadata: tooManyMetadata},
			},
			{
				name: "oversized metadata key",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Metadata: map[string]string{"gvr": "v1/pods", strings.Repeat("k", MaxScopeCursorMetadataKeyBytes+1): "v"}},
			},
			{
				name: "oversized metadata value",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Metadata: map[string]string{"gvr": "v1/pods", "extra": strings.Repeat("v", MaxScopeCursorMetadataValueBytes+1)}},
			},
			{
				name: "oversized metadata compact JSON (>4096B)",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Metadata: tooLargeMetadataJSON},
			},
			{
				name: "missing gvr metadata",
				snap: ScopeCursorSnapshot{ScopeID: "s", CursorValue: "10", Metadata: map[string]string{"namespace": "default"}},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if _, err := WatchCheckpointFromScopeCursor(tc.snap); err == nil {
					t.Fatalf("WatchCheckpointFromScopeCursor(%s) error = nil, want bound/validation error", tc.name)
				}
			})
		}
	})
}
