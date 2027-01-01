// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import "time"

// Object is one live Kubernetes object row in kubernetes_live_objects_current.
// Every field is metadata: callers must never place Secret or ConfigMap data
// values, or object annotations, in any field, including MetadataSummary.
type Object struct {
	// ClusterID and ObjectID form the primary key. ObjectID is the
	// collector's replay-stable identity for one live object.
	ClusterID string
	ObjectID  string
	// GenerationID, FencingToken, and ObservedAt order writes for the
	// same key under the generation-aware fence: within one generation
	// the higher FencingToken wins, then ObservedAt; across generations
	// the later ObservedAt wins, then FencingToken, then GenerationID.
	// An empty GenerationID means the write's generation.
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time

	Namespace            string
	Kind                 string
	APIVersion           string
	GroupVersionResource string
	Name                 string
	UID                  string
	ServiceAccount       string
	NodeName             string
	PodPhase             string
	DesiredReplicas      *int32
	ReadyReplicas        *int32
	AvailableReplicas    *int32
	Labels               map[string]string
	ImageRefs            []string
	Hostnames            []string
	LBHostnames          []string
	ArgoCDApp            string
	OwningRepoID         string
	WorkloadID           string
	Environment          string
	NodeInstanceType     string
	ObservationSource    string
	// MetadataSummary is an explicit per-kind allowlist of metadata fields
	// (ports, storage class, data key names, reference names, revisions).
	MetadataSummary map[string]any
}

// Deletion is positive evidence that one live object was deleted (a
// tombstoned fact). It removes the stored row only when the stored row is not
// newer than the deletion under the same fencing rule upserts use.
type Deletion struct {
	ObjectID string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time
}

// GenerationWrite is one cluster scope generation's projection into
// kubernetes_live_objects_current.
type GenerationWrite struct {
	ScopeID      string
	GenerationID string
	ClusterID    string
	// Objects are upserted under the fencing rule.
	Objects []Object
	// Deletions remove rows for tombstoned objects under the fencing rule.
	Deletions []Deletion
	// Complete reports a complete cluster snapshot: no partial-list or
	// forbidden warning and no quarantined fact. When true, the store prunes
	// every absent row for the scope and cluster.
	Complete bool
	// PruneKinds, when Complete is false, restricts absent-row pruning to the
	// named Kubernetes kinds (trimmed, deduplicated, sorted) under the same
	// cluster advisory lock, active-generation check, and fencing rule. Leave
	// empty on partial generations whose completeness per kind is not proven.
	PruneKinds []string
	// FencingToken and PruneWatermark bound the prune under the
	// generation-aware fencing rule upserts and tombstones use: a row is
	// pruned only when the prune fence (GenerationID, FencingToken,
	// PruneWatermark) strictly outranks it, so a newer generation on its
	// first lease prunes rows an older retried generation left behind and
	// a late retry of an older complete generation cannot delete rows a
	// newer generation wrote. FencingToken is honored
	// when HasFencingToken is true or the token is positive; a positive
	// token is never discarded, so it cannot widen the prune.
	FencingToken int64
	// HasFencingToken reports that FencingToken came from the generation's
	// facts. An empty generation has no facts to carry one: the store then
	// reads the generation's fence from generation_commit_fences, and when
	// none exists prunes by PruneWatermark alone, only when the generation is
	// the scope's recorded active generation under the cluster lock
	// (otherwise PruneStatusNotActive).
	HasFencingToken bool
	// PruneWatermark is the prune's observed_at bound. When zero, the store
	// uses the generation's scope_generations.observed_at, and skips the
	// prune when that row is absent.
	PruneWatermark time.Time
}

// WriteResult reports what one GenerationWrite changed.
type WriteResult struct {
	// Upserted counts rows inserted or updated.
	Upserted int64
	// StaleSkipped counts objects whose stored row was newer, so the upsert
	// left it unchanged.
	StaleSkipped int64
	// Deleted counts rows removed by Deletions.
	Deleted int64
	// Pruned counts rows removed because a complete or kind-scoped partial
	// generation did not observe them.
	Pruned int64
	// PruneStatus is "applied", "partial_applied", "not_complete",
	// "no_watermark", "not_active", or "superseded".
	PruneStatus string
	// PruneFenceSource names where an applied prune's fencing bound came
	// from: "write", "commit_fence", or "watermark_only". Empty when no
	// prune ran.
	PruneFenceSource string
	// Superseded reports that another generation was active for the scope
	// when the cluster lock was taken, so the write changed nothing.
	Superseded bool
}

// Prune status values reported in WriteResult.PruneStatus.
const (
	PruneStatusApplied        = "applied"
	PruneStatusPartialApplied = "partial_applied"
	PruneStatusNotComplete    = "not_complete"
	PruneStatusNoWatermark    = "no_watermark"
	PruneStatusSuperseded     = "superseded"
	// PruneStatusNotActive reports a complete generation with no fencing
	// token and no commit fence whose scope records no active generation:
	// with no token bound, the prune runs only for the verified active
	// generation, so it is skipped.
	PruneStatusNotActive = "not_active"
)

// Prune fence source values reported in WriteResult.PruneFenceSource.
const (
	// PruneFenceSourceWrite bounds the prune by GenerationWrite.FencingToken.
	PruneFenceSourceWrite = "write"
	// PruneFenceSourceCommitFence bounds the prune by the generation's
	// highest generation_commit_fences token.
	PruneFenceSourceCommitFence = "commit_fence"
	// PruneFenceSourceWatermarkOnly bounds the prune by observed_at alone,
	// for a generation with neither fact tokens nor a commit fence.
	PruneFenceSourceWatermarkOnly = "watermark_only"
)
