// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"time"
)

// ErrLeaseLost reports that shard lease renewal failed or returned false while
// a shard pass was running, cancelling shard work so exclusivity cannot split.
var ErrLeaseLost = errors.New("relationship backstop shard lease lost")

// Default shard, window, polling, concurrency, and lease bounds for the
// stateless sharded relationship maintenance backstop.
const (
	DefaultShardCount   = 16
	DefaultWindowLimit  = 64
	DefaultPollInterval = time.Minute
	DefaultWorkers      = 2
	DefaultLeaseTTL     = 2 * time.Minute
)

// Partition identifies one active repository (scope_id, generation_id).
type Partition struct {
	ScopeID      string
	GenerationID string
}

// DriftCandidate carries the lightweight index/metadata snapshot read per
// active repository partition in a shard window (zero fact_records payload reads).
type DriftCandidate struct {
	Partition         Partition
	PhaseCommittedAt  *time.Time
	ReopenOwed        bool
	MemoFingerprint   *string
	ArgoCDIndexed     bool
	HasArgoCDManifest bool
	ArgoCDFreshnessAt *time.Time
}

// CorpusState carries per-sweep corpus-wide watermarks loaded once at the start
// of each RunOnce sweep and shared across all shard ticks.
type CorpusState struct {
	CurrentCatalogFP                 string
	LatestProducerIdentityActivation *time.Time
}

// WindowSnapshot holds one bounded shard window of active repository partitions.
type WindowSnapshot struct {
	Partitions []DriftCandidate
	HasMore    bool
}

// RepairResult summarizes work performed by Store.RepairPartitions for one
// shard window.
type RepairResult struct {
	RelationshipPublished int
	ReopenedByDomain      map[string]int
}

// LeaseStore coordinates transient shard ownership across reducer replicas.
type LeaseStore interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

// Store reads corpus watermarks, bounded shard metadata windows, and repairs
// only drifted partitions and changed correlations.
type Store interface {
	LoadCorpusState(ctx context.Context) (CorpusState, error)
	LoadShardWindow(ctx context.Context, shardID, shardCount int, cursor string, limit int) (WindowSnapshot, error)
	RepairPartitions(ctx context.Context, corpusState CorpusState, relationshipDrifted []Partition, allWindow []Partition) (RepairResult, error)
}
