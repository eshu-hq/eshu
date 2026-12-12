// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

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

	pgrollup "github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// Domain names the single-owner IntentStore partition lease for the
	// advisory catalog rollup maintainer.
	Domain = "advisory_catalog_rollup"

	// MaintainerEnabledEnv is the operator kill switch for the reducer
	// maintainer (defaults to true when unset).
	MaintainerEnabledEnv = "ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED"

	// Phase values for telemetry and structured logs.
	PhaseBackfill   = "backfill"
	PhaseDirtyDrain = "dirty_drain"
	PhaseFullSweep  = "full_sweep"

	// Outcome values for telemetry and structured logs.
	OutcomeSucceeded = "succeeded"
	OutcomeSkipped   = "skipped"
	OutcomeFailed    = "failed"

	defaultLeaseOwner   = "advisory-catalog-rollup-maintainer"
	defaultPollInterval = 15 * time.Second
	// defaultLeaseTTL exceeds pgrollup.DefaultFullSweepReadTimeout (5m) and is
	// renewed periodically while a tick runs so a long sweep never drops its
	// partition lease mid-flight.
	defaultLeaseTTL                = 6 * time.Minute
	minHeartbeatInterval           = 5 * time.Millisecond
	maxConsecutiveLeaseRenewErrors = 2
	// advisoryRollupLeaseRenewMaxTimeout caps each heartbeat renewal at
	// min(TTL, 5s) on its shutdown-surviving context (#12560).
	advisoryRollupLeaseRenewMaxTimeout = 5 * time.Second
	maxBackoff                         = 5 * time.Minute
)

// Store is the storage contract Maintainer drives on each leased tick.
// Implemented by *pgrollup.Store.
type Store interface {
	EnsureState(ctx context.Context) (pgrollup.State, error)
	ShouldRunFullSweep(state pgrollup.State, now time.Time) bool
	RunFullSweep(ctx context.Context) (pgrollup.SweepResult, error)
	DirtyQueueDepth(ctx context.Context) (maxSeq int64, count int64, err error)
	DrainDirtyScopes(ctx context.Context) (pgrollup.DrainResult, error)
}

// PartitionLeaseManager claims and releases the single-owner partition lease
// so only one reducer replica maintains advisory_catalog_rollup at a time.
type PartitionLeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

// Maintainer runs the periodic leased backfill, dirty-scope drain, and
// periodic full-resweep backstop for advisory_catalog_rollup.
type Maintainer struct {
	Store        Store
	LeaseManager PartitionLeaseManager
	LeaseOwner   string
	LeaseTTL     time.Duration
	PollInterval time.Duration
	Now          func() time.Time
	Wait         func(context.Context, time.Duration) error
	Logger       *slog.Logger
	Instruments  *telemetry.Instruments
	Tracer       trace.Tracer

	// heartbeatTicks, when set, replaces the renewal ticker so a test can
	// make a tick and a stop ready together (#12560).
	heartbeatTicks <-chan time.Time
}

func (m Maintainer) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

func (m Maintainer) pollInterval() time.Duration {
	if m.PollInterval > 0 {
		return m.PollInterval
	}
	return defaultPollInterval
}

func (m Maintainer) wait(ctx context.Context, d time.Duration) error {
	if m.Wait != nil {
		return m.Wait(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (m Maintainer) validate() error {
	if m.Store == nil {
		return fmt.Errorf("advisory catalog rollup store is required")
	}
	if m.LeaseManager == nil {
		return fmt.Errorf("advisory catalog rollup lease manager is required")
	}
	return nil
}

// RunOnce executes one leased maintenance tick. workRemains is true when more
// dirty marks remain queued so Run can immediately schedule the next tick
// without sleeping the full poll interval.
func (m Maintainer) RunOnce(ctx context.Context) (workRemains bool, err error) {
	if err := m.validate(); err != nil {
		return false, err
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return false, fmt.Errorf("claim advisory catalog rollup lease: %w", ctx.Err())
	}
	owner := m.leaseOwner()
	ttl := m.leaseTTL()
	claimed, err := m.claimLease(ctx, owner, ttl)
	if err != nil {
		// Release on every claim error: a claim can return granted=true
		// together with an error after committing (#12560).
		claimErr := fmt.Errorf("claim advisory catalog rollup lease: %w", err)
		m.releaseLease(ctx, owner, claimErr)
		return false, claimErr
	}
	if !claimed {
		return false, nil
	}

	workCtx, cancelWork := context.WithCancel(ctx)
	stopHeartbeat := m.startLeaseHeartbeat(workCtx, cancelWork, owner, ttl)
	defer func() {
		stopHeartbeat()
		cancelWork()
		m.releaseLease(ctx, owner, nil)
	}()

	state, err := m.Store.EnsureState(workCtx)
	if err != nil {
		return false, err
	}
	m.recordBackfillGauge(workCtx, state.ContractVersion == pgrollup.ContractVersion && state.BackfillComplete)

	if state.ContractVersion > pgrollup.ContractVersion {
		if m.Logger != nil {
			m.Logger.Info("advisory catalog rollup maintainer standing down for newer contract",
				slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
				slog.Int64("stored_contract_version", state.ContractVersion),
				slog.Int64("binary_contract_version", pgrollup.ContractVersion),
			)
		}
		return false, nil
	}

	if m.Store.ShouldRunFullSweep(state, m.now()) {
		phase := PhaseFullSweep
		if !state.BackfillComplete || state.ContractVersion < pgrollup.ContractVersion {
			phase = PhaseBackfill
		}
		return m.runSweepPhase(workCtx, phase)
	}

	_, depth, err := m.Store.DirtyQueueDepth(workCtx)
	if err != nil {
		return false, err
	}
	m.recordDirtyQueueDepth(workCtx, depth)
	if depth == 0 {
		return false, nil
	}
	return m.runDirtyDrainPhase(workCtx)
}

func (m Maintainer) startLeaseHeartbeat(
	workCtx context.Context,
	cancelWork context.CancelFunc,
	owner string,
	ttl time.Duration,
) func() {
	interval := ttl / 3
	if interval < minHeartbeatInterval {
		interval = minHeartbeatInterval
	}
	renewTimeout := advisoryRollupLeaseRenewMaxTimeout
	if ttl < renewTimeout {
		renewTimeout = ttl
	}
	hbCtx, stopHB := context.WithCancel(workCtx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticks := m.heartbeatTicks
		if ticks == nil {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			ticks = ticker.C
		}
		lastRenewed := time.Now()
		consecutiveErrors := 0
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticks:
				// select picks at random among ready cases, so a stop
				// can be ready beside the tick: re-check it so no
				// renewal starts after stop.
				if hbCtx.Err() != nil {
					return
				}
				// WithoutCancel so a stop landed mid-renewal never
				// abandons the claim mid-statement (#12560); the
				// per-call bound still applies.
				renewCtx, cancelRenew := context.WithTimeout(context.WithoutCancel(hbCtx), renewTimeout)
				ok, renewErr := m.LeaseManager.ClaimPartitionLease(renewCtx, Domain, 0, 1, owner, ttl)
				cancelRenew()
				// A renewal error that lands after stop is logged and
				// dropped: no error class proves the lease was lost and the
				// owner-scoped release follows. A refusal is always
				// reported, even after stop: it means another owner
				// holds the lease (#12560).
				if renewErr != nil && hbCtx.Err() != nil {
					telemetry.LogDroppedLeaseRenewalError(hbCtx, m.Logger, telemetry.PhaseReduction,
						Domain, 0, 1, owner, renewErr)
					return
				}
				if renewErr != nil {
					consecutiveErrors++
					sinceRenew := time.Since(lastRenewed)
					if consecutiveErrors >= maxConsecutiveLeaseRenewErrors || sinceRenew >= ttl {
						if m.Logger != nil {
							m.Logger.Error("advisory catalog rollup lease renewal exhausted window; canceling active pass",
								slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
								slog.String("domain", Domain),
								slog.String("lease_owner", owner),
								slog.Int("consecutive_errors", consecutiveErrors),
								slog.Duration("since_last_renewal", sinceRenew),
								slog.Duration("lease_ttl", ttl),
								slog.Any("error", renewErr),
							)
						}
						cancelWork()
						return
					}
					if m.Logger != nil {
						m.Logger.Warn("failed to renew advisory catalog rollup lease",
							slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
							slog.String("domain", Domain),
							slog.String("lease_owner", owner),
							slog.Int("consecutive_errors", consecutiveErrors),
							slog.Any("error", renewErr),
						)
					}
					continue
				}
				if !ok {
					if m.Logger != nil {
						m.Logger.Warn("lost advisory catalog rollup lease during tick; canceling active pass",
							slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
							slog.String("domain", Domain),
							slog.String("lease_owner", owner),
						)
					}
					cancelWork()
					return
				}
				consecutiveErrors = 0
				lastRenewed = time.Now()
			}
		}
	}()
	return func() {
		stopHB()
		wg.Wait()
	}
}

func (m Maintainer) runSweepPhase(ctx context.Context, phase string) (bool, error) {
	spanCtx, span := m.startSpan(ctx, phase)
	defer span.End()

	started := m.now()
	res, err := m.Store.RunFullSweep(spanCtx)
	elapsed := m.now().Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		m.recordRun(spanCtx, phase, OutcomeFailed, elapsed, res.KeysScanned)
		return false, err
	}
	if res.StoodDown || res.SkippedLockBusy {
		m.recordRun(spanCtx, phase, OutcomeSkipped, elapsed, res.KeysScanned)
		return false, nil
	}
	m.recordRun(spanCtx, phase, OutcomeSucceeded, elapsed, res.KeysScanned)
	if res.Completed {
		m.recordBackfillGauge(spanCtx, true)
	}
	if m.Logger != nil {
		m.Logger.Info("advisory catalog rollup sweep completed",
			slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
			slog.String("phase", phase),
			slog.Int64("sweep_id", res.SweepID),
			slog.String("started_from_cursor", res.StartedFromCursor),
			slog.Int64("keys_scanned", res.KeysScanned),
			slog.Int64("batches_committed", res.BatchesCommitted),
			slog.Int64("upserted", res.Upserted),
			slog.Int64("deleted", res.Deleted),
			slog.Int64("catchup_dirty_rows_drained", res.CatchupDirtyRowsDrained),
			slog.Duration("duration", elapsed),
		)
	}
	_, remaining, depthErr := m.Store.DirtyQueueDepth(spanCtx)
	if depthErr == nil {
		m.recordDirtyQueueDepth(spanCtx, remaining)
		return remaining > 0, nil
	}
	return false, nil
}

func (m Maintainer) runDirtyDrainPhase(ctx context.Context) (bool, error) {
	spanCtx, span := m.startSpan(ctx, PhaseDirtyDrain)
	defer span.End()

	started := m.now()
	res, err := m.Store.DrainDirtyScopes(spanCtx)
	elapsed := m.now().Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		m.recordRun(spanCtx, PhaseDirtyDrain, OutcomeFailed, elapsed, res.KeysRecomputed)
		return false, err
	}
	if res.SkippedLockBusy {
		m.recordRun(spanCtx, PhaseDirtyDrain, OutcomeSkipped, elapsed, res.KeysRecomputed)
		return false, nil
	}
	m.recordRun(spanCtx, PhaseDirtyDrain, OutcomeSucceeded, elapsed, res.KeysRecomputed)
	m.recordDirtyRowsDrained(spanCtx, res.DirtyRowsDrained)
	m.recordDirtyQueueDepth(spanCtx, res.RemainingDirtyRows)
	if m.Logger != nil {
		m.Logger.Info("advisory catalog rollup dirty scopes drained",
			slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
			slog.String("phase", PhaseDirtyDrain),
			slog.Int64("dirty_rows_drained", res.DirtyRowsDrained),
			slog.Int64("dirty_scopes_drained", res.DirtyScopesDrained),
			slog.Int64("keys_recomputed", res.KeysRecomputed),
			slog.Int64("batches_committed", res.BatchesCommitted),
			slog.Int64("upserted", res.Upserted),
			slog.Int64("deleted", res.Deleted),
			slog.Int64("remaining_dirty_rows", res.RemainingDirtyRows),
			slog.Duration("duration", elapsed),
		)
	}
	return res.RemainingDirtyRows > 0, nil
}

// Run runs the maintainer loop until ctx is canceled. Loop errors are logged
// and retried with bounded exponential backoff; Run never returns a loop error
// to reducer.Service.Run.
func (m Maintainer) Run(ctx context.Context) error {
	if err := m.validate(); err != nil {
		if m.Logger != nil {
			m.Logger.Error("advisory catalog rollup maintainer misconfigured; stopping loop",
				slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
				slog.Any("error", err),
			)
		}
		return nil
	}
	baseInterval := m.pollInterval()
	backoff := baseInterval
	for {
		if ctx.Err() != nil {
			return nil
		}
		workRemains, err := m.RunOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if m.Logger != nil {
				m.Logger.Warn("advisory catalog rollup tick failed; retrying with backoff",
					slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
					slog.Duration("backoff", backoff),
					slog.Any("error", err),
				)
			}
			if waitErr := m.wait(ctx, backoff); waitErr != nil {
				return nil
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}
		backoff = baseInterval
		if workRemains {
			continue
		}
		if waitErr := m.wait(ctx, baseInterval); waitErr != nil {
			return nil
		}
	}
}

func (m Maintainer) startSpan(ctx context.Context, phase string) (context.Context, trace.Span) {
	if m.Tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return m.Tracer.Start(
		ctx,
		telemetry.SpanReducerAdvisoryCatalogRollup,
		trace.WithAttributes(attribute.String("phase", phase)),
	)
}

func (m Maintainer) recordRun(ctx context.Context, phase, outcome string, elapsed time.Duration, keys int64) {
	if m.Instruments == nil {
		return
	}
	if m.Instruments.AdvisoryCatalogRollupRuns != nil {
		m.Instruments.AdvisoryCatalogRollupRuns.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrPhase(phase),
			telemetry.AttrOutcome(outcome),
		))
	}
	if m.Instruments.AdvisoryCatalogRollupDuration != nil {
		m.Instruments.AdvisoryCatalogRollupDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
			telemetry.AttrPhase(phase),
		))
	}
	if keys > 0 && m.Instruments.AdvisoryCatalogRollupKeysRecomputed != nil {
		m.Instruments.AdvisoryCatalogRollupKeysRecomputed.Add(ctx, keys, metric.WithAttributes(
			telemetry.AttrPhase(phase),
		))
	}
}

func (m Maintainer) recordDirtyRowsDrained(ctx context.Context, count int64) {
	if count > 0 && m.Instruments != nil && m.Instruments.AdvisoryCatalogRollupDirtyRowsDrained != nil {
		m.Instruments.AdvisoryCatalogRollupDirtyRowsDrained.Add(ctx, count)
	}
}

func (m Maintainer) recordDirtyQueueDepth(ctx context.Context, depth int64) {
	if m.Instruments != nil && m.Instruments.AdvisoryCatalogRollupDirtyQueueDepth != nil {
		m.Instruments.AdvisoryCatalogRollupDirtyQueueDepth.Record(ctx, depth)
	}
}

func (m Maintainer) recordBackfillGauge(ctx context.Context, complete bool) {
	if m.Instruments == nil || m.Instruments.AdvisoryCatalogRollupBackfillComplete == nil {
		return
	}
	val := int64(0)
	if complete {
		val = 1
	}
	m.Instruments.AdvisoryCatalogRollupBackfillComplete.Record(ctx, val)
}
