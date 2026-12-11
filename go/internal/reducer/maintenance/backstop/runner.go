// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// LeaseDomain identifies the stateless sharded backstop's partition lease in
// shared_projection_partition_leases and internal/reducer/retirement/plan.go.
const LeaseDomain = "relationship_maintenance_backstop"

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
	// Lease claim and release bounds (#12560): every claim, renewal, and
	// release runs on a shutdown-surviving context bounded at 10s, so a
	// stalled database can delay shutdown by up to 20s per shard.
	defaultClaimTimeout   = 10 * time.Second
	defaultReleaseTimeout = 10 * time.Second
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

// Config bounds the stateless sharded backstop runner.
type Config struct {
	Owner        string
	ShardCount   int
	WindowLimit  int
	PollInterval time.Duration
	Workers      int
	LeaseTTL     time.Duration
}

func (c Config) withDefaults() Config {
	if c.Owner == "" {
		c.Owner = "relationship-maintenance-backstop"
	}
	if c.ShardCount <= 0 {
		c.ShardCount = DefaultShardCount
	}
	if c.WindowLimit <= 0 {
		c.WindowLimit = DefaultWindowLimit
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.Workers <= 0 {
		c.Workers = DefaultWorkers
	}
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = DefaultLeaseTTL
	}
	return c
}

// DetectPartitionDrift classifies whether candidate requires targeted
// relationship maintenance under Option 2A's zero-probe steady-state contract.
func DetectPartitionDrift(
	candidate DriftCandidate,
	currentCatalogFP string,
) (string, bool) {
	if candidate.PhaseCommittedAt == nil {
		return telemetry.RelationshipBackstopDriftReasonMissingPhase, true
	}
	if candidate.ReopenOwed {
		return telemetry.RelationshipBackstopDriftReasonReopenOwed, true
	}
	if !candidate.ArgoCDIndexed {
		return telemetry.RelationshipBackstopDriftReasonArgoCDStale, true
	}
	if candidate.HasArgoCDManifest && candidate.ArgoCDFreshnessAt != nil && candidate.PhaseCommittedAt.Before(*candidate.ArgoCDFreshnessAt) {
		return telemetry.RelationshipBackstopDriftReasonArgoCDStale, true
	}
	if !candidate.HasArgoCDManifest && (candidate.MemoFingerprint == nil || *candidate.MemoFingerprint != currentCatalogFP) {
		return telemetry.RelationshipBackstopDriftReasonMemoStale, true
	}
	return "", false
}

// Runner periodically scans deterministic scope_id hash shards using bounded
// keyset windows, repairing only drifted partitions and changed correlations.
type Runner struct {
	Store       Store
	LeaseStore  LeaseStore
	Config      Config
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
	Tracer      trace.Tracer

	mu      sync.Mutex
	cursors map[int]string
}

// Run sweeps all shards periodically until ctx is canceled.
func (r *Runner) Run(ctx context.Context) error {
	if r == nil || r.Store == nil || r.LeaseStore == nil {
		return nil
	}
	cfg := r.Config.withDefaults()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := r.RunOnce(ctx); err != nil && ctx.Err() == nil && r.Logger != nil {
			r.Logger.Warn("relationship backstop sweep failed", slog.String("error", err.Error()))
		}
		timer := time.NewTimer(cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// RunOnce executes one bounded sweep across all configured shards.
func (r *Runner) RunOnce(ctx context.Context) error {
	if r == nil || r.Store == nil || r.LeaseStore == nil {
		return fmt.Errorf("relationship backstop runner requires Store and LeaseStore")
	}
	corpusState, err := r.Store.LoadCorpusState(ctx)
	if err != nil {
		return fmt.Errorf("load relationship backstop corpus state: %w", err)
	}
	cfg := r.Config.withDefaults()
	workers := min(cfg.Workers, cfg.ShardCount)
	shards := make(chan int, cfg.ShardCount)
	startOffset := ownerShardOffset(cfg.Owner, cfg.ShardCount)
	for i := range cfg.ShardCount {
		shards <- (startOffset + i) % cfg.ShardCount
	}
	close(shards)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for shardID := range shards {
				if ctx.Err() != nil {
					return
				}
				if err := r.runShard(ctx, cfg, corpusState, shardID); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("shard %d: %w", shardID, err))
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// claimShardLease claims or renews one shard lease on a
// shutdown-surviving context bounded by defaultClaimTimeout (#12560).
func (r *Runner) claimShardLease(ctx context.Context, cfg Config, shardID int) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultClaimTimeout)
	defer cancel()
	return r.LeaseStore.ClaimPartitionLease(claimCtx, LeaseDomain, shardID, cfg.ShardCount, cfg.Owner, cfg.LeaseTTL)
}

// releaseShardLease releases one shard lease on a shutdown-surviving
// context bounded by defaultReleaseTimeout. claimErr is the claim error
// that triggered the release, or nil at shard exit. Since
// ReleasePartitionLease begins its transaction on this context, its
// COMMIT is bounded by the same 10s.
func (r *Runner) releaseShardLease(ctx context.Context, cfg Config, shardID int, claimErr error) {
	releaseCtx, cancelRelease := context.WithTimeout(context.WithoutCancel(ctx), defaultReleaseTimeout)
	defer cancelRelease()
	releaseErr := r.LeaseStore.ReleasePartitionLease(releaseCtx, LeaseDomain, shardID, cfg.ShardCount, cfg.Owner)
	if releaseErr == nil || r.Logger == nil {
		return
	}
	attrs := []any{
		slog.String("lease_domain", LeaseDomain),
		slog.Int("shard_id", shardID),
		slog.Int("partition_id", shardID),
		slog.Int("partition_count", cfg.ShardCount),
		slog.String("lease_owner", cfg.Owner),
		slog.String("error", releaseErr.Error()),
	}
	if claimErr != nil {
		attrs = append(attrs,
			slog.String("release_trigger", "claim_error"),
			slog.String("claim_error", claimErr.Error()))
	} else {
		attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
	}
	r.Logger.Warn("release relationship backstop shard lease failed; the lease expires on its TTL", attrs...)
}

func (r *Runner) runShard(ctx context.Context, cfg Config, corpusState CorpusState, shardID int) error {
	shardStart := time.Now()
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	claimed, err := r.claimShardLease(ctx, cfg, shardID)
	if err != nil {
		// Release on every claim error: a claim can return granted=true
		// together with an error after committing (#12560).
		claimErr := fmt.Errorf("claim shard lease: %w", err)
		r.releaseShardLease(ctx, cfg, shardID, claimErr)
		r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeError, time.Since(shardStart))
		return claimErr
	}
	if !claimed {
		r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeContended, time.Since(shardStart))
		return nil
	}

	workCtx, cancelWork := context.WithCancelCause(ctx)
	defer cancelWork(nil)

	heartbeatCtx, cancelHeartbeat := context.WithCancel(workCtx)
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		interval := max(cfg.LeaseTTL/2, time.Millisecond)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatCtx.Done():
				return
			case <-ticker.C:
				renewed, renewErr := r.claimShardLease(heartbeatCtx, cfg, shardID)
				if heartbeatCtx.Err() != nil {
					return
				}
				if renewErr != nil || !renewed {
					var leaseErr error
					if renewErr != nil {
						leaseErr = fmt.Errorf("%w (shard=%d owner=%s): %w", ErrLeaseLost, shardID, cfg.Owner, renewErr)
					} else {
						leaseErr = fmt.Errorf("%w (shard=%d owner=%s renewed=false)", ErrLeaseLost, shardID, cfg.Owner)
					}
					if r.Logger != nil {
						attrs := []any{
							telemetry.EventAttr("relationship_backstop.lease_lost"),
							slog.String("lease_domain", LeaseDomain),
							slog.Int("shard_id", shardID),
							slog.String("owner", cfg.Owner),
							slog.Bool("renewed", renewed),
						}
						if renewErr != nil {
							attrs = append(attrs, slog.String("error", renewErr.Error()))
						}
						r.Logger.Warn("relationship backstop shard lease lost", attrs...)
					}
					cancelWork(leaseErr)
					return
				}
			}
		}
	}()
	stopHeartbeat := func() {
		cancelHeartbeat()
		<-heartbeatDone
	}
	defer func() {
		stopHeartbeat()
		r.releaseShardLease(ctx, cfg, shardID, nil)
	}()

	cursor := r.cursorFor(shardID)
	snapshot, err := r.Store.LoadShardWindow(workCtx, shardID, cfg.ShardCount, cursor, cfg.WindowLimit)
	if err != nil {
		stopHeartbeat()
		if cause := leaseLostCause(workCtx); cause != nil {
			r.Instruments.RecordRelationshipBackstopShard(context.WithoutCancel(ctx), telemetry.RelationshipMaintenanceOutcomeLeaseLost, time.Since(shardStart))
			return cause
		}
		r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeError, time.Since(shardStart))
		return fmt.Errorf("load shard window (cursor=%q): %w", cursor, err)
	}
	if cause := leaseLostCause(workCtx); cause != nil {
		stopHeartbeat()
		r.Instruments.RecordRelationshipBackstopShard(context.WithoutCancel(ctx), telemetry.RelationshipMaintenanceOutcomeLeaseLost, time.Since(shardStart))
		return cause
	}

	if len(snapshot.Partitions) == 0 {
		stopHeartbeat()
		if cause := leaseLostCause(workCtx); cause != nil {
			r.Instruments.RecordRelationshipBackstopShard(context.WithoutCancel(ctx), telemetry.RelationshipMaintenanceOutcomeLeaseLost, time.Since(shardStart))
			return cause
		}
		r.setCursor(shardID, "")
		r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeSuccess, time.Since(shardStart))
		return nil
	}

	allWindow := make([]Partition, 0, len(snapshot.Partitions))
	driftedPartitions := make([]Partition, 0)
	driftCounts := make(map[string]int64)
	for _, candidate := range snapshot.Partitions {
		allWindow = append(allWindow, candidate.Partition)
		if reason, drifted := DetectPartitionDrift(candidate, corpusState.CurrentCatalogFP); drifted {
			driftedPartitions = append(driftedPartitions, candidate.Partition)
			driftCounts[reason]++
		}
	}
	for reason, count := range driftCounts {
		r.Instruments.RecordRelationshipBackstopDrift(ctx, reason, count)
	}

	triggerStart := time.Now()
	repairResult, err := r.Store.RepairPartitions(workCtx, corpusState, driftedPartitions, allWindow)
	stopHeartbeat()
	if leaseCause := leaseLostCause(workCtx); err != nil || leaseCause != nil {
		metricCtx := context.WithoutCancel(ctx)
		r.Instruments.RecordRelationshipIncrementalTrigger(metricCtx, telemetry.RelationshipIncrementalTriggerKindBackstop, telemetry.RelationshipMaintenanceOutcomeError, time.Since(triggerStart))
		if leaseCause != nil {
			r.Instruments.RecordRelationshipBackstopShard(metricCtx, telemetry.RelationshipMaintenanceOutcomeLeaseLost, time.Since(shardStart))
			return leaseCause
		}
		r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeError, time.Since(shardStart))
		return fmt.Errorf("repair drifted partitions: %w", err)
	}

	var totalCorrelationReopened int64
	for _, reopened := range repairResult.ReopenedByDomain {
		totalCorrelationReopened += int64(reopened)
	}
	if totalCorrelationReopened > 0 {
		r.Instruments.RecordRelationshipBackstopDrift(ctx, telemetry.RelationshipBackstopDriftReasonCorrelationChanged, totalCorrelationReopened)
	}

	triggerOutcome := telemetry.RelationshipMaintenanceOutcomeSkipped
	if len(driftedPartitions) > 0 || totalCorrelationReopened > 0 {
		triggerOutcome = telemetry.RelationshipMaintenanceOutcomeSuccess
	}
	r.Instruments.RecordRelationshipIncrementalTrigger(ctx, telemetry.RelationshipIncrementalTriggerKindBackstop, triggerOutcome, time.Since(triggerStart))

	if !snapshot.HasMore || len(snapshot.Partitions) < cfg.WindowLimit {
		r.setCursor(shardID, "")
	} else {
		r.setCursor(shardID, snapshot.Partitions[len(snapshot.Partitions)-1].Partition.ScopeID)
	}
	r.Instruments.RecordRelationshipBackstopShard(ctx, telemetry.RelationshipMaintenanceOutcomeSuccess, time.Since(shardStart))
	return nil
}

func leaseLostCause(ctx context.Context) error {
	if cause := context.Cause(ctx); errors.Is(cause, ErrLeaseLost) {
		return cause
	}
	return nil
}

// CursorSnapshot returns the current in-memory cursor positions keyed by shard ID.
func (r *Runner) CursorSnapshot() map[int]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int]string, len(r.cursors))
	for k, v := range r.cursors {
		out[k] = v
	}
	return out
}

func (r *Runner) cursorFor(shardID int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cursors == nil {
		return ""
	}
	return r.cursors[shardID]
}

func (r *Runner) setCursor(shardID int, cursor string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cursors == nil {
		r.cursors = make(map[int]string)
	}
	r.cursors[shardID] = cursor
}

func ownerShardOffset(owner string, shardCount int) int {
	if shardCount <= 1 || owner == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(owner))
	return int(h.Sum32()&0x7fffffff) % shardCount
}
