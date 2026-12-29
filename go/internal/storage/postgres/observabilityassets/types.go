// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

import "time"

// PruneStatus constants describe why a generation write pruned or skipped
// pruning absent rows.
const (
	PruneStatusApplied     = "applied"
	PruneStatusNotComplete = "not_complete"
	PruneStatusSuperseded  = "superseded"
	PruneStatusNoWatermark = "no_watermark"
	PruneStatusNotActive   = "not_active"
)

// PruneFenceSource constants record which fencing bound governed an applied
// prune.
const (
	PruneFenceSourceWrite         = "write"
	PruneFenceSourceCommitFence   = "commit_fence"
	PruneFenceSourceWatermarkOnly = "watermark_only"
)

// Asset is one allowlisted current-state row in observability_assets_current.
type Asset struct {
	AssetID string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID      string
	FencingToken      int64
	AssetKind         string
	Provider          string
	SourceClass       string
	SourceInstanceID  string
	ProviderObjectUID string
	Title             string
	Name              string
	FolderTitle       string
	ServiceName       string
	Namespace         string
	Environment       string
	ClusterName       string
	State             string
	Severity          string
	SanitizedURL      string
	Tags              []string
	DatasourceUIDs    []string
	ReferencedMetrics []string
	Labels            map[string]string
	MetadataSummary   map[string]any
	ObservedAt        time.Time
}

// Deletion is one tombstoned asset to remove under the fencing rule.
type Deletion struct {
	AssetID string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time
}

// GenerationWrite describes one committed scope generation to apply atomically.
type GenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Assets          []Asset
	Deletions       []Deletion
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
}

// WriteResult summarizes rows affected by ReplaceScopeGeneration.
type WriteResult struct {
	Upserted         int64
	StaleSkipped     int64
	Deleted          int64
	Pruned           int64
	Superseded       bool
	PruneStatus      string
	PruneFenceSource string
}

// ScopeProbe is the #12436 zero-refresh probe answer for one scope
// generation.
type ScopeProbe struct {
	// HasRows reports whether the scope owns any observability_assets_current row.
	HasRows bool
	// ActiveGenerationID is ingestion_scopes.active_generation_id for the
	// scope; empty when the column is NULL or the scope row is absent.
	ActiveGenerationID string
	// Superseded is true when ActiveGenerationID is set and differs from the
	// probed generation: the same rule ReplaceScopeGeneration applies, so a
	// superseded zero-refresh intent touches neither the graph nor the read
	// model.
	Superseded bool
}
