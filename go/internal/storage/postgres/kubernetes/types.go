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
	// FencingToken and ObservedAt order writes for the same key: a write
	// replaces a stored row only with a higher FencingToken, or the same
	// token and an ObservedAt no older than the stored one.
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
	ObjectID     string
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
	// forbidden warning and no quarantined fact. Only a complete generation
	// prunes rows absent from it.
	Complete bool
	// FencingToken bounds the prune: rows with a higher token survive.
	FencingToken int64
	// PruneWatermark bounds the prune: only rows observed strictly before it
	// are pruned, so a late retry of an older complete generation cannot
	// delete rows a newer generation wrote. When zero, the store uses the
	// generation's scope_generations.observed_at, and skips the prune when
	// that row is absent.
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
	// Pruned counts rows removed because a complete generation did not
	// observe them.
	Pruned int64
	// PruneStatus is "applied", "not_complete", "no_watermark", or
	// "superseded".
	PruneStatus string
	// Superseded reports that another generation was active for the scope
	// when the cluster lock was taken, so the write changed nothing.
	Superseded bool
}

// Prune status values reported in WriteResult.PruneStatus.
const (
	PruneStatusApplied     = "applied"
	PruneStatusNotComplete = "not_complete"
	PruneStatusNoWatermark = "no_watermark"
	PruneStatusSuperseded  = "superseded"
)
