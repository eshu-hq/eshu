// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	phaseReindexSearchIndexPartition         = "reindex_search_index_partition"
	reasonSearchIndexPartitionReindex        = "search_index_partition_reindex"
	reasonSearchIndexPartitionReindexCleanup = "search_index_partition_reindex_cleanup"

	defaultSearchIndexReindexTimeout             = 30 * time.Minute
	defaultSearchIndexReindexCooldown            = 24 * time.Hour
	defaultSearchIndexReindexMinIndexBytes       = int64(4) << 30
	defaultSearchIndexReindexMaxIndexBytes       = int64(256) << 30
	defaultSearchIndexReindexMinIndexBytesPerRow = int64(8) << 10

	reindexOutcomeReindexed            = "reindexed"
	reindexOutcomeSkippedLockHeld      = "skipped_lock_held"
	reindexOutcomeSkippedAdvisoryBusy  = "skipped_advisory_busy"
	reindexOutcomeSkippedStaleStats    = "skipped_stale_stats"
	reindexOutcomeSkippedMaxIndexBytes = "skipped_max_index_bytes"
	reindexOutcomeFailed               = "failed"
)

// SearchIndexReindexRequest bounds one automated online PK REINDEX INDEX
// CONCURRENTLY attempt on a single terms partition leaf (#11944 Stage 2).
type SearchIndexReindexRequest struct {
	Leaf          string
	EstimatedRows int64
	Timeout       time.Duration
}

// SearchIndexReindexResult summarizes one completed or skipped PK reindex call.
type SearchIndexReindexResult struct {
	Leaf             string
	Partition        string
	IndexBytesBefore int64
	IndexBytesAfter  int64
	BytesReclaimed   int64
	Duration         time.Duration
	Outcome          string
	CleanupErr       error
}

// PartitionReindexer runs an online per-leaf REINDEX INDEX CONCURRENTLY pass
// against the terms search index primary key (#11944 Stage 2).
type PartitionReindexer interface {
	ReindexSearchIndexPartition(context.Context, SearchIndexReindexRequest) (SearchIndexReindexResult, error)
}

func (r *Runner) reindexSearchIndexPartitionIfDue(
	ctx context.Context,
	policy Policy,
	census PartitionSizesResult,
	censusOK bool,
) {
	if r.PartitionReindexer == nil || !policy.SearchIndexReindexEnabled || !censusOK || ctx.Err() != nil {
		return
	}

	timeout := policy.SearchIndexReindexTimeout
	if timeout <= 0 {
		timeout = defaultSearchIndexReindexTimeout
	}
	cooldown := policy.SearchIndexReindexCooldown
	if cooldown <= 0 {
		cooldown = defaultSearchIndexReindexCooldown
	}
	minIndexBytes := policy.SearchIndexReindexMinIndexBytes
	if minIndexBytes <= 0 {
		minIndexBytes = defaultSearchIndexReindexMinIndexBytes
	}
	maxIndexBytes := policy.SearchIndexReindexMaxIndexBytes
	if maxIndexBytes <= 0 {
		maxIndexBytes = defaultSearchIndexReindexMaxIndexBytes
	}
	minIndexBytesPerRow := policy.SearchIndexReindexMinIndexBytesPerRow
	if minIndexBytesPerRow <= 0 {
		minIndexBytesPerRow = defaultSearchIndexReindexMinIndexBytesPerRow
	}

	now := r.now()
	candidates := selectEligibleReindexCandidates(census.Leaves, minIndexBytes, minIndexBytesPerRow, r.lastSearchIndexReindex, now, cooldown)
	for _, cand := range candidates {
		if ctx.Err() != nil {
			return
		}
		if r.lastSearchIndexReindex == nil {
			r.lastSearchIndexReindex = make(map[string]time.Time)
		}
		key := reindexCooldownKey(cand)
		if cand.IndexBytes > maxIndexBytes {
			// Skip oversized leaves safely without running DDL or consuming
			// another eligible leaf's cycle slot, and cool down per leaf.
			r.lastSearchIndexReindex[key] = r.now()
			r.recordSearchIndexReindexSkippedMaxIndexBytes(ctx, cand, maxIndexBytes)
			continue
		}

		started := time.Now()
		res, err := r.PartitionReindexer.ReindexSearchIndexPartition(ctx, SearchIndexReindexRequest{
			Leaf:          cand.Leaf,
			EstimatedRows: cand.EstimatedRows,
			Timeout:       timeout,
		})
		dur := res.Duration
		if dur <= 0 {
			dur = time.Since(started)
		}
		partition := cmp.Or(res.Partition, cand.Partition)
		leafName := cmp.Or(res.Leaf, cand.Leaf)

		if err != nil {
			if !generationRetentionLeaseLost(ctx) {
				r.lastSearchIndexReindex[key] = r.now()
			}
			res.Partition = partition
			res.Leaf = leafName
			res.Duration = dur
			res.Outcome = reindexOutcomeFailed
			r.recordSearchIndexReindexFailure(ctx, res, err)
			return
		}

		outcome := cmp.Or(res.Outcome, reindexOutcomeReindexed)
		res.Partition = partition
		res.Leaf = leafName
		res.Duration = dur
		res.Outcome = outcome

		r.recordSearchIndexReindexSuccess(ctx, res)
		if outcome == reindexOutcomeSkippedStaleStats {
			// Stale/reset pg_stat rows cannot distinguish bloat from a live
			// leaf without reading a tuple; leave cooldown unset and continue to
			// any lower-ranked eligible leaf in this cycle.
			continue
		}
		r.lastSearchIndexReindex[key] = r.now()
		return
	}
}

func selectEligibleReindexCandidates(
	leaves []PartitionLeafSize,
	minIndexBytes int64,
	minIndexBytesPerRow int64,
	lastAttempt map[string]time.Time,
	now time.Time,
	cooldown time.Duration,
) []PartitionLeafSize {
	candidates := make([]PartitionLeafSize, 0, len(leaves))
	for _, leaf := range leaves {
		if leaf.IndexBytes < minIndexBytes {
			continue
		}
		// Trigger strictly on PK IndexBytes/EstimatedRows (never TotalBytes), so
		// retained heap after PK shrink never re-triggers reindex. Zero-row
		// leaves remain candidates for O(1) emptiness verification.
		if leaf.EstimatedRows > 0 {
			indexBytesPerRow := float64(leaf.IndexBytes) / float64(leaf.EstimatedRows)
			if indexBytesPerRow < float64(minIndexBytesPerRow) {
				continue
			}
		}
		if len(lastAttempt) > 0 {
			if prev, ok := lastAttempt[reindexCooldownKey(leaf)]; ok && now.Sub(prev) < cooldown {
				continue
			}
		}
		candidates = append(candidates, leaf)
	}
	slices.SortFunc(candidates, func(a, b PartitionLeafSize) int {
		if c := cmp.Compare(b.IndexBytes, a.IndexBytes); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Leaf, b.Leaf); c != 0 {
			return c
		}
		return cmp.Compare(a.Partition, b.Partition)
	})
	return candidates
}

func reindexCooldownKey(leaf PartitionLeafSize) string {
	return cmp.Or(leaf.Leaf, leaf.Partition)
}

func (r *Runner) recordSearchIndexReindexSuccess(ctx context.Context, res SearchIndexReindexResult) {
	durSeconds := res.Duration.Seconds()
	if r.Instruments != nil {
		if r.Instruments.SearchIndexPartitionReindexRuns != nil {
			r.Instruments.SearchIndexPartitionReindexRuns.Add(ctx, 1, metric.WithAttributes(
				attribute.String("partition", res.Partition),
				attribute.String("outcome", res.Outcome),
			))
		}
		if res.Outcome == reindexOutcomeReindexed && res.BytesReclaimed > 0 && r.Instruments.SearchIndexPartitionReindexBytesReclaimed != nil {
			r.Instruments.SearchIndexPartitionReindexBytesReclaimed.Add(ctx, res.BytesReclaimed, metric.WithAttributes(
				attribute.String("partition", res.Partition),
			))
		}
		if r.Instruments.SearchIndexPartitionReindexDuration != nil {
			r.Instruments.SearchIndexPartitionReindexDuration.Record(ctx, durSeconds, metric.WithAttributes(
				attribute.String("partition", res.Partition),
				attribute.String("outcome", res.Outcome),
			))
		}
		if r.Instruments.GenerationRetentionPhaseDuration != nil {
			r.Instruments.GenerationRetentionPhaseDuration.Record(ctx, durSeconds, metric.WithAttributes(
				attribute.String("phase", phaseReindexSearchIndexPartition),
			))
		}
	}
	if r.Logger == nil {
		return
	}
	attrs := []any{
		slog.String("partition", res.Partition),
		slog.String("leaf", res.Leaf),
		slog.Int64("index_bytes_before", res.IndexBytesBefore),
		slog.Int64("index_bytes_after", res.IndexBytesAfter),
		slog.Int64("bytes_reclaimed", res.BytesReclaimed),
		slog.Float64("duration_seconds", durSeconds),
		slog.String("outcome", res.Outcome),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	}
	if res.Outcome == reindexOutcomeReindexed {
		r.Logger.InfoContext(ctx, "generation retention search index partition reindex completed", attrs...)
		return
	}
	r.Logger.WarnContext(ctx, "generation retention search index partition reindex skipped", attrs...)
}

func (r *Runner) recordSearchIndexReindexSkippedMaxIndexBytes(ctx context.Context, cand PartitionLeafSize, maxIndexBytes int64) {
	partition := cmp.Or(cand.Partition, cand.Leaf)
	leafName := cmp.Or(cand.Leaf, cand.Partition)
	if r.Instruments != nil && r.Instruments.SearchIndexPartitionReindexRuns != nil {
		r.Instruments.SearchIndexPartitionReindexRuns.Add(ctx, 1, metric.WithAttributes(
			attribute.String("partition", partition),
			attribute.String("outcome", reindexOutcomeSkippedMaxIndexBytes),
		))
	}
	if r.Logger != nil {
		r.Logger.WarnContext(
			ctx,
			"generation retention search index partition reindex skipped: index size exceeds max guard",
			slog.String("partition", partition),
			slog.String("leaf", leafName),
			slog.Int64("index_bytes", cand.IndexBytes),
			slog.Int64("max_index_bytes", maxIndexBytes),
			slog.String("outcome", reindexOutcomeSkippedMaxIndexBytes),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

func (r *Runner) recordSearchIndexReindexFailure(ctx context.Context, res SearchIndexReindexResult, err error) {
	durSeconds := res.Duration.Seconds()
	if r.Instruments != nil {
		if r.Instruments.SearchIndexPartitionReindexRuns != nil {
			r.Instruments.SearchIndexPartitionReindexRuns.Add(ctx, 1, metric.WithAttributes(
				attribute.String("partition", res.Partition),
				attribute.String("outcome", reindexOutcomeFailed),
			))
		}
		if r.Instruments.SearchIndexPartitionReindexDuration != nil {
			r.Instruments.SearchIndexPartitionReindexDuration.Record(ctx, durSeconds, metric.WithAttributes(
				attribute.String("partition", res.Partition),
				attribute.String("outcome", reindexOutcomeFailed),
			))
		}
		if r.Instruments.GenerationRetentionPhaseDuration != nil {
			r.Instruments.GenerationRetentionPhaseDuration.Record(ctx, durSeconds, metric.WithAttributes(
				attribute.String("phase", phaseReindexSearchIndexPartition),
			))
		}
		if r.Instruments.GenerationRetentionFailures != nil {
			r.Instruments.GenerationRetentionFailures.Add(ctx, 1, metric.WithAttributes(
				attribute.String("reason", reasonSearchIndexPartitionReindex),
			))
			if res.CleanupErr != nil {
				r.Instruments.GenerationRetentionFailures.Add(ctx, 1, metric.WithAttributes(
					attribute.String("reason", reasonSearchIndexPartitionReindexCleanup),
				))
			}
		}
	}
	if r.Logger != nil {
		r.Logger.ErrorContext(
			ctx,
			"generation retention search index partition reindex failed",
			slog.String("partition", res.Partition),
			slog.String("leaf", res.Leaf),
			slog.Int64("index_bytes_before", res.IndexBytesBefore),
			slog.Int64("index_bytes_after", res.IndexBytesAfter),
			slog.Int64("bytes_reclaimed", res.BytesReclaimed),
			slog.Float64("duration_seconds", durSeconds),
			slog.String("outcome", reindexOutcomeFailed),
			log.Err(err),
			telemetry.FailureClassAttr("generation_retention_search_index_partition_reindex_error"),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
		if res.CleanupErr != nil {
			r.Logger.WarnContext(
				ctx,
				"generation retention search index partition invalid index cleanup failed",
				slog.String("partition", res.Partition),
				slog.String("leaf", res.Leaf),
				slog.String("cleanup_error", res.CleanupErr.Error()),
				telemetry.FailureClassAttr("generation_retention_search_index_partition_reindex_cleanup_error"),
				telemetry.PhaseAttr(telemetry.PhaseReduction),
			)
		}
	}
}
