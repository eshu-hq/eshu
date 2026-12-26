// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// MaxCoalescedWatchDeltas is the maximum number of distinct object UIDs
	// retained in one WatchDeltaBatch before failing safe to a full relist.
	MaxCoalescedWatchDeltas = 256

	// MaxResourceVersionBytes bounds Kubernetes opaque resourceVersion strings.
	MaxResourceVersionBytes = 128

	// DefaultMaxDeltaAge is the maximum elapsed duration since the last
	// authoritative full relist before watch deltas fall back to a full relist.
	DefaultMaxDeltaAge = time.Hour

	// MaxScopeCursorValueBytes bounds ScopeCursorSnapshot.CursorValue, mirroring collector_scope_cursors.
	MaxScopeCursorValueBytes = 4096
	// MaxScopeCursorETagBytes bounds ScopeCursorSnapshot.ETag, mirroring collector_scope_cursors.
	MaxScopeCursorETagBytes = 512
	// MaxScopeCursorSerialBytes bounds ScopeCursorSnapshot.Serial, mirroring collector_scope_cursors.
	MaxScopeCursorSerialBytes = 256
	// MaxScopeCursorMetadataEntries bounds the entry count in ScopeCursorSnapshot.Metadata.
	MaxScopeCursorMetadataEntries = 16
	// MaxScopeCursorMetadataKeyBytes bounds each metadata key in ScopeCursorSnapshot.Metadata.
	MaxScopeCursorMetadataKeyBytes = 64
	// MaxScopeCursorMetadataValueBytes bounds each metadata value in ScopeCursorSnapshot.Metadata.
	MaxScopeCursorMetadataValueBytes = 256
	// MaxScopeCursorMetadataJSONBytes bounds compact JSON bytes of ScopeCursorSnapshot.Metadata.
	MaxScopeCursorMetadataJSONBytes = 4096
)

const (
	metadataKeyGVR                 = "gvr"
	metadataKeyNamespace           = "namespace"
	metadataKeyMode                = "mode"
	metadataKeyLastFullReconcileAt = "last_full_reconcile_at"
	metadataKeyMaxDeltaAge         = "max_delta_age"
)

// WatchEventAction classifies a Kubernetes watch stream event.
type WatchEventAction string

const (
	// WatchEventActionAdded indicates an object appeared in the watch stream.
	WatchEventActionAdded WatchEventAction = "added"
	// WatchEventActionModified indicates an existing object was updated.
	WatchEventActionModified WatchEventAction = "modified"
	// WatchEventActionDeleted indicates an object was deleted (tombstone).
	WatchEventActionDeleted WatchEventAction = "deleted"
	// WatchEventActionBookmark advances the opaque resourceVersion watermark
	// without carrying an object mutation.
	WatchEventActionBookmark WatchEventAction = "bookmark"
)

// Valid reports whether the watch event action is in the closed vocabulary.
func (a WatchEventAction) Valid() bool {
	switch a {
	case WatchEventActionAdded, WatchEventActionModified, WatchEventActionDeleted, WatchEventActionBookmark:
		return true
	default:
		return false
	}
}

// ReconciliationMode identifies whether a watch delta window can be applied
// incrementally or requires an authoritative full relist.
type ReconciliationMode string

const (
	// ReconciliationModeWatchDelta applies coalesced per-UID watch deltas.
	ReconciliationModeWatchDelta ReconciliationMode = "watch_delta"
	// ReconciliationModeFullRelist performs an authoritative full list/relist.
	ReconciliationModeFullRelist ReconciliationMode = "full_relist"
)

// WatchCheckpoint tracks the durable opaque resourceVersion watermark and
// full-relist backstop timestamp for one Kubernetes watch stream.
type WatchCheckpoint struct {
	ClusterScopeID       string
	Namespace            string
	GroupVersionResource string
	ResourceVersion      string
	BookmarkAt           time.Time
	LastFullReconcileAt  time.Time
	MaxDeltaAge          time.Duration
}

// EffectiveMaxDeltaAge returns MaxDeltaAge when positive or DefaultMaxDeltaAge
// when zero.
func (c WatchCheckpoint) EffectiveMaxDeltaAge() time.Duration {
	if c.MaxDeltaAge <= 0 {
		return DefaultMaxDeltaAge
	}
	return c.MaxDeltaAge
}

// Validate checks structural fields and byte bounds on a WatchCheckpoint.
// An empty ResourceVersion is allowed here so CoalesceWatchDeltas can fail
// safe to a full relist; ToScopeCursorSnapshot enforces non-empty RV.
func (c WatchCheckpoint) Validate() error {
	c = c.normalized()
	if c.ClusterScopeID == "" {
		return fmt.Errorf("kubernetes freshness: cluster_scope_id is required")
	}
	if len(c.ClusterScopeID) > MaxScopeCursorMetadataValueBytes || containsControlByte(c.ClusterScopeID) {
		return fmt.Errorf("kubernetes freshness: cluster_scope_id must be <= %d bytes without CR/LF/NUL", MaxScopeCursorMetadataValueBytes)
	}
	if c.GroupVersionResource == "" {
		return fmt.Errorf("kubernetes freshness: group_version_resource is required")
	}
	if len(c.GroupVersionResource) > MaxScopeCursorMetadataValueBytes || containsControlByte(c.GroupVersionResource) {
		return fmt.Errorf("kubernetes freshness: group_version_resource must be <= %d bytes without CR/LF/NUL", MaxScopeCursorMetadataValueBytes)
	}
	if len(c.Namespace) > MaxScopeCursorMetadataValueBytes || containsControlByte(c.Namespace) {
		return fmt.Errorf("kubernetes freshness: namespace must be <= %d bytes without CR/LF/NUL", MaxScopeCursorMetadataValueBytes)
	}
	if err := validateResourceVersionFormat(c.ResourceVersion); err != nil {
		return err
	}
	if c.MaxDeltaAge < 0 {
		return fmt.Errorf("kubernetes freshness: max_delta_age must not be negative")
	}
	return nil
}

func (c WatchCheckpoint) normalized() WatchCheckpoint {
	c.ClusterScopeID = strings.TrimSpace(c.ClusterScopeID)
	c.Namespace = strings.TrimSpace(c.Namespace)
	c.GroupVersionResource = strings.TrimSpace(c.GroupVersionResource)
	c.ResourceVersion = strings.TrimSpace(c.ResourceVersion)
	if !c.BookmarkAt.IsZero() {
		c.BookmarkAt = c.BookmarkAt.UTC()
	}
	if !c.LastFullReconcileAt.IsZero() {
		c.LastFullReconcileAt = c.LastFullReconcileAt.UTC()
	}
	return c
}

// WatchDeltaEvent is one normalized event received on a Kubernetes watch stream.
type WatchDeltaEvent struct {
	Action          WatchEventAction
	GVR             string
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	ObservedAt      time.Time
}

func (e WatchDeltaEvent) normalized() WatchDeltaEvent {
	e.Action = WatchEventAction(strings.TrimSpace(string(e.Action)))
	e.GVR = strings.TrimSpace(e.GVR)
	e.Namespace = strings.TrimSpace(e.Namespace)
	e.Name = strings.TrimSpace(e.Name)
	e.UID = strings.TrimSpace(e.UID)
	e.ResourceVersion = strings.TrimSpace(e.ResourceVersion)
	if !e.ObservedAt.IsZero() {
		e.ObservedAt = e.ObservedAt.UTC()
	}
	return e
}

// WatchDeltaBatch is the bounded coalesced watch-delta output for one watch
// window. When RequiresFullRelist is true, Mode is ReconciliationModeFullRelist,
// Events is nil, and LatestResourceVersion is empty.
type WatchDeltaBatch struct {
	Checkpoint            WatchCheckpoint
	NextCheckpoint        WatchCheckpoint
	Mode                  ReconciliationMode
	RequiresFullRelist    bool
	FullRelistReason      string
	LatestResourceVersion string
	Events                []WatchDeltaEvent
	RawEventCount         int
	BookmarkCount         int
}

// ScopeCursorSnapshot mirrors collector_scope_cursors fields for bidirectional
// checkpoint conversion without importing postgres storage packages.
type ScopeCursorSnapshot struct {
	ScopeID     string
	CursorValue string
	ETag        string
	Serial      string
	WatermarkAt *time.Time
	Metadata    map[string]string
	CASVersion  int64
	UpdatedAt   time.Time
}

// Validate enforces all collector_scope_cursors byte and metadata bounds.
func (s ScopeCursorSnapshot) Validate() error {
	scopeID := strings.TrimSpace(s.ScopeID)
	if scopeID == "" {
		return fmt.Errorf("kubernetes freshness: scope_id is required")
	}
	if containsControlByte(scopeID) {
		return fmt.Errorf("kubernetes freshness: scope_id must not contain CR/LF/NUL")
	}
	if len(s.CursorValue) > MaxScopeCursorValueBytes {
		return fmt.Errorf("kubernetes freshness: cursor_value exceeds %d bytes", MaxScopeCursorValueBytes)
	}
	if strings.IndexByte(s.CursorValue, 0) >= 0 {
		return fmt.Errorf("kubernetes freshness: cursor_value must not contain NUL bytes")
	}
	if len(s.ETag) > MaxScopeCursorETagBytes {
		return fmt.Errorf("kubernetes freshness: etag exceeds %d bytes", MaxScopeCursorETagBytes)
	}
	if containsControlByte(s.ETag) {
		return fmt.Errorf("kubernetes freshness: etag must not contain CR/LF/NUL")
	}
	if len(s.Serial) > MaxScopeCursorSerialBytes {
		return fmt.Errorf("kubernetes freshness: serial exceeds %d bytes", MaxScopeCursorSerialBytes)
	}
	if containsControlByte(s.Serial) {
		return fmt.Errorf("kubernetes freshness: serial must not contain CR/LF/NUL")
	}
	if len(s.Metadata) > MaxScopeCursorMetadataEntries {
		return fmt.Errorf("kubernetes freshness: metadata exceeds %d entries", MaxScopeCursorMetadataEntries)
	}
	for k, v := range s.Metadata {
		if k == "" {
			return fmt.Errorf("kubernetes freshness: metadata key must not be empty")
		}
		if len(k) > MaxScopeCursorMetadataKeyBytes {
			return fmt.Errorf("kubernetes freshness: metadata key %q exceeds %d bytes", k, MaxScopeCursorMetadataKeyBytes)
		}
		if strings.IndexByte(k, 0) >= 0 {
			return fmt.Errorf("kubernetes freshness: metadata key must not contain NUL bytes")
		}
		if len(v) > MaxScopeCursorMetadataValueBytes {
			return fmt.Errorf("kubernetes freshness: metadata value for %q exceeds %d bytes", k, MaxScopeCursorMetadataValueBytes)
		}
		if strings.IndexByte(v, 0) >= 0 {
			return fmt.Errorf("kubernetes freshness: metadata value for %q must not contain NUL bytes", k)
		}
	}
	if len(s.Metadata) > 0 {
		encoded, err := json.Marshal(s.Metadata)
		if err != nil {
			return fmt.Errorf("kubernetes freshness: encode metadata: %w", err)
		}
		if len(encoded) > MaxScopeCursorMetadataJSONBytes {
			return fmt.Errorf("kubernetes freshness: metadata JSON exceeds %d bytes", MaxScopeCursorMetadataJSONBytes)
		}
	}
	return nil
}

func validateResourceVersionFormat(rv string) error {
	if rv == "" {
		return nil
	}
	if len(rv) > MaxResourceVersionBytes {
		return fmt.Errorf("kubernetes freshness: resource_version exceeds %d bytes", MaxResourceVersionBytes)
	}
	if containsControlByte(rv) {
		return fmt.Errorf("kubernetes freshness: resource_version must not contain CR/LF/NUL")
	}
	return nil
}

func containsControlByte(value string) bool {
	return strings.ContainsAny(value, "\x00\r\n")
}
