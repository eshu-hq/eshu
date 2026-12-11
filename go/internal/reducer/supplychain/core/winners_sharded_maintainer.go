// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// runSharded runs ShardCount concurrent shard worker goroutines (shardID in
// 0..ShardCount-1) alongside the audit goroutine (#11940). Shard 0 owns global
// contract-driven full sweeps, supports-ready full sweeps, stand-down/waiting
// logging, and watermark/dirty-log gauge sampling; all K shards execute
// independent keyed ticks concurrently when the stored contract matches and the
// supports gate is ready.
func (m SupplyChainImpactWinnersMaintainer) runSharded(
	ctx context.Context,
	sharded SupplyChainImpactWinnersShardedKeyedRebuilder,
) error {
	var wg sync.WaitGroup
	if m.Auditor != nil && m.AuditInterval > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.runAuditLoop(ctx)
		}()
	}
	shardCount := m.ShardCount
	for shardID := 0; shardID < shardCount; shardID++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			m.runShardLoop(ctx, sharded, id, shardCount)
		}(shardID)
	}
	wg.Wait()
	return nil
}

// runShardLoop drives one shard's tick cadence until ctx is cancelled.
// Bounded ticks re-tick immediately; errors back off exponentially up to
// maxSupplyChainImpactWinnersBackoff.
func (m SupplyChainImpactWinnersMaintainer) runShardLoop(
	ctx context.Context,
	sharded SupplyChainImpactWinnersShardedKeyedRebuilder,
	shardID, shardCount int,
) {
	backoff := m.interval()
	standingDown, supportsWaiting := false, false
	for {
		if ctx.Err() != nil {
			return
		}
		res, contract, down, err := m.runShardContractTick(ctx, sharded, shardID, shardCount)
		bounded := err == nil && !res.Skipped && res.Bounded
		if err == nil && shardID == 0 {
			m.noteStandDown(ctx, &standingDown, down, contract)
			m.noteSupportsWaiting(ctx, &supportsWaiting, res.SupportsNotReady)
		}
		switch {
		case err != nil:
			if m.Logger != nil {
				m.Logger.Error("supply chain impact winners shard resweep failed",
					slog.Int("shard_id", shardID),
					slog.Int("shard_count", shardCount),
					"error", err,
				)
			}
			backoff *= 2
			if backoff > maxSupplyChainImpactWinnersBackoff {
				backoff = maxSupplyChainImpactWinnersBackoff
			}
		case bounded:
			backoff = 0
		default:
			backoff = m.interval()
		}
		if err := m.sleep(ctx, backoff); err != nil {
			return
		}
	}
}

// runShardContractTick checks the supports gate and stored contract for one
// shard tick. Shard 0 runs full sweeps and stand-down telemetry; shards 1..K-1
// run only when the contract is current and no supports-ready full is owed.
func (m SupplyChainImpactWinnersMaintainer) runShardContractTick(
	ctx context.Context,
	sharded SupplyChainImpactWinnersShardedKeyedRebuilder,
	shardID, shardCount int,
) (result SupplyChainImpactWinnersResweep, contract SupplyChainImpactWinnersContract, standDown bool, err error) {
	if m.SupportsGate != nil {
		gate, err := m.SupportsGate.WinnersSupportsGate(ctx)
		if err != nil {
			return SupplyChainImpactWinnersResweep{}, contract, false, fmt.Errorf("read winners supports gate: %w", err)
		}
		if !gate.Ready {
			if shardID == 0 {
				m.sampleWatermark(ctx)
				m.sampleDirtyLog(ctx)
				m.Instruments.RecordSupplyChainImpactWinnersSupportsNotReady(ctx, telemetry.SupplyChainImpactWinnersPathKeyed)
			}
			return SupplyChainImpactWinnersResweep{Skipped: true, SupportsNotReady: true, ShardID: shardID, ShardCount: shardCount}, contract, false, nil
		}
		if gate.FullNeeded {
			if shardID != 0 {
				return SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, contract, false, nil
			}
			return m.runContractTick(ctx)
		}
	}
	contract, err = m.Contract.WinnersContract(ctx)
	if err != nil {
		return SupplyChainImpactWinnersResweep{}, contract, false, fmt.Errorf("read winners contract: %w", err)
	}
	action, _ := decideWinnersContract(contract)
	if action != winnersContractRunKeyed {
		if shardID != 0 {
			return SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, contract, action == winnersContractStandDown, nil
		}
		return m.runDecidedContractTick(ctx)
	}
	if shardID == 0 {
		stored := contract.StoredVersion
		if !contract.HasVersion {
			stored = 0
		}
		m.Instruments.RecordSupplyChainImpactWinnersContract(stored, contract.BinaryVersion)
	}
	result, err = m.runShardedKeyedTick(ctx, sharded, shardID, shardCount)
	if err == nil && result.StoodDown {
		m.Instruments.RecordSupplyChainImpactWinnersStandDown(ctx)
		return result, contract, false, nil
	}
	if err == nil && !result.Skipped && result.Path == telemetry.SupplyChainImpactWinnersPathFull {
		m.Instruments.RecordSupplyChainImpactWinnersFullResweep(ctx, fullResweepReason(result, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap))
	}
	return result, contract, false, err
}

// runShardedKeyedTick claims shard shardID's partition lease and runs one
// sharded keyed tick under its per-shard advisory lock.
func (m SupplyChainImpactWinnersMaintainer) runShardedKeyedTick(
	ctx context.Context,
	sharded SupplyChainImpactWinnersShardedKeyedRebuilder,
	shardID, shardCount int,
) (result SupplyChainImpactWinnersResweep, err error) {
	if shardID == 0 {
		m.sampleWatermark(ctx)
		m.sampleDirtyLog(ctx)
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return SupplyChainImpactWinnersResweep{}, fmt.Errorf("claim winners shard %d lease: %w", shardID, ctx.Err())
	}
	claimed, err := m.claimWinnersLease(ctx, SupplyChainImpactWinnersDomain, shardID, shardCount)
	if err != nil {
		claimErr := fmt.Errorf("claim winners shard %d lease: %w", shardID, err)
		_ = m.releaseWinnersLease(ctx, SupplyChainImpactWinnersDomain, shardID, shardCount, claimErr)
		return SupplyChainImpactWinnersResweep{}, claimErr
	}
	if !claimed {
		return SupplyChainImpactWinnersResweep{Skipped: true, ShardID: shardID, ShardCount: shardCount}, nil
	}
	defer func() {
		if relErr := m.releaseWinnersLease(ctx, SupplyChainImpactWinnersDomain, shardID, shardCount, nil); relErr != nil && err == nil {
			err = fmt.Errorf("release winners shard %d lease: %w", shardID, relErr)
		}
	}()

	ctx, span := m.startResweepSpan(ctx)
	span.SetAttributes(
		attribute.Int("shard_id", shardID),
		attribute.Int("shard_count", shardCount),
	)
	started := time.Now()
	end := m.Instruments.BeginSupplyChainImpactWinnersResweep(telemetry.SupplyChainImpactWinnersPathKeyed)
	result, rbErr := sharded.ResweepWinnersKeyedShard(ctx, shardID, shardCount)
	end()
	elapsed := time.Since(started)
	if rbErr != nil {
		span.RecordError(rbErr)
		span.SetStatus(codes.Error, "winners shard resweep failed")
		span.End()
		return SupplyChainImpactWinnersResweep{}, fmt.Errorf("resweep winners shard %d: %w", shardID, rbErr)
	}
	if result.StoodDown {
		span.SetAttributes(attribute.Bool("stood_down", true))
		span.End()
		return result, nil
	}
	if result.Skipped {
		m.emitResweepSkipped(ctx, span)
		span.End()
		return result, nil
	}
	stamp := result.Watermark
	if stamp.IsZero() {
		// Global watermark is incomplete until all shards have stamped at least
		// once; avoid advancing the global watermark age gauge prematurely.
		m.emitShardResweepWithoutGlobalWatermark(ctx, span, result, elapsed)
	} else {
		m.emitResweep(ctx, span, stamp, result, elapsed)
	}
	span.End()
	return result, nil
}

// emitShardResweepWithoutGlobalWatermark records per-tick metrics, span, and
// log for a sharded tick committed before all K shards have stamped their
// initial watermark row, leaving the global watermark age gauge unchanged.
func (m SupplyChainImpactWinnersMaintainer) emitShardResweepWithoutGlobalWatermark(
	ctx context.Context,
	span trace.Span,
	r SupplyChainImpactWinnersResweep,
	elapsed time.Duration,
) {
	path := r.Path
	if path == "" {
		path = telemetry.SupplyChainImpactWinnersPathKeyed
	}
	span.SetAttributes(
		attribute.String(telemetry.MetricDimensionPath, path),
		attribute.Int64("keys", r.Keys),
		attribute.Bool("bounded", r.Bounded),
		attribute.Int64("remaining", r.Remaining),
	)
	if in := m.Instruments; in != nil {
		if in.SupplyChainImpactWinnersResweepDuration != nil {
			in.SupplyChainImpactWinnersResweepDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(telemetry.AttrPath(path)))
		}
		m.recordKeyedSignals(ctx, r)
	}
	if m.Logger != nil {
		m.Logger.InfoContext(ctx, "supply chain impact winners shard resweep committed (awaiting global watermark)",
			slog.Int("shard_id", r.ShardID),
			slog.Int("shard_count", r.ShardCount),
			slog.Int64("keys", r.Keys),
			slog.Int64("remaining", r.Remaining),
			slog.Float64("duration_seconds", elapsed.Seconds()),
		)
	}
}
