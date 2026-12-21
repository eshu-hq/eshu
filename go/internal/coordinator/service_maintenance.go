// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// defaultFreshnessClaimReapLimit bounds how many stuck AWS/GCP freshness
// claims one reap pass reclaims (#4576), mirroring
// workflow.DefaultExpiredClaimLimit's order of magnitude.
const defaultFreshnessClaimReapLimit = 100

// awsFreshnessReapLimit returns the configured freshness-claim reap row
// limit, falling back to defaultFreshnessClaimReapLimit when unset.
func (s Service) awsFreshnessReapLimit() int {
	if s.Config.FreshnessClaimReapLimit > 0 {
		return s.Config.FreshnessClaimReapLimit
	}
	return defaultFreshnessClaimReapLimit
}

// gcpFreshnessReapLimit is awsFreshnessReapLimit's GCP counterpart. AWS and
// GCP freshness claims share one reap-limit knob since both trigger tables
// share the identical claim/reclaim shape (#4576).
func (s Service) gcpFreshnessReapLimit() int {
	return s.awsFreshnessReapLimit()
}

func (s Service) runAWSFreshnessHandoff(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.AWSFreshnessTriggers == nil {
		return nil
	}
	observedAt := s.now().UTC()
	instances, err := s.Store.ListCollectorInstances(ctx)
	if err != nil {
		return fmt.Errorf("list durable collector instances for AWS freshness handoff: %w", err)
	}
	filtered, err := s.filterCollectorInstancesByEgress(ctx, observedAt, instances)
	if err != nil {
		return err
	}
	return s.scheduleAWSFreshnessWork(ctx, observedAt, filtered)
}

func (s Service) runGCPFreshnessHandoff(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.GCPFreshnessTriggers == nil {
		return nil
	}
	observedAt := s.now().UTC()
	instances, err := s.Store.ListCollectorInstances(ctx)
	if err != nil {
		return fmt.Errorf("list durable collector instances for GCP freshness handoff: %w", err)
	}
	filtered, err := s.filterCollectorInstancesByEgress(ctx, observedAt, instances)
	if err != nil {
		return err
	}
	return s.scheduleGCPFreshnessWork(ctx, observedAt, filtered)
}

func (s Service) runActiveMaintenance(ctx context.Context) error {
	if err := s.runReapExpiredClaims(ctx); err != nil {
		return fmt.Errorf("reap expired claims: %w", err)
	}
	// Reap stuck AWS/GCP freshness claims before this tick's handoff so a
	// trigger stranded at 'claimed' by a prior mid-batch abort or coordinator
	// crash is back in 'queued' in time for scheduleAWSFreshnessWork/
	// scheduleGCPFreshnessWork to claim it again this same tick (#4576).
	if err := s.runReapExpiredAWSFreshnessClaims(ctx); err != nil {
		return fmt.Errorf("reap expired AWS freshness trigger claims: %w", err)
	}
	if err := s.runReapExpiredGCPFreshnessClaims(ctx); err != nil {
		return fmt.Errorf("reap expired GCP freshness trigger claims: %w", err)
	}
	if err := s.runAWSFreshnessHandoff(ctx); err != nil {
		return fmt.Errorf("handoff AWS freshness triggers: %w", err)
	}
	if err := s.runGCPFreshnessHandoff(ctx); err != nil {
		return fmt.Errorf("handoff GCP freshness triggers: %w", err)
	}
	webhookHandoffErr := s.runCICDRunWebhookHandoff(ctx)
	if webhookHandoffErr != nil && s.Logger != nil {
		s.Logger.Warn("ci/cd webhook handoff failed; maintenance continues", "error", webhookHandoffErr)
	}
	if err := s.runReapExpiredIncidentFreshnessClaims(ctx); err != nil {
		return fmt.Errorf("reap expired incident freshness trigger claims: %w", err)
	}
	if err := s.runIncidentFreshnessHandoff(ctx); err != nil {
		return fmt.Errorf("handoff incident freshness triggers: %w", err)
	}
	if err := s.runSemanticProviderClaims(ctx); err != nil {
		return fmt.Errorf("drain semantic provider claims: %w", err)
	}
	// Retire never-claimed pending work items for non-claiming instances
	// before expiring stale runs and reconciling runs, so paused instances
	// close their runs immediately instead of stalling coordinator health
	// (eshu-hq/eshu#12884).
	if err := s.runRetireUnclaimedNonClaimingWorkItems(ctx); err != nil {
		return fmt.Errorf("retire unclaimed work items for non-claiming instances: %w", err)
	}
	// Expire stale open runs before reconciling them so a wedged run's
	// freshly terminal rows let the same pass's reconcile close the run
	// and release its targets' open-target guard (eshu-hq/eshu#10791).
	if err := s.runExpireStaleOpenRuns(ctx); err != nil {
		return fmt.Errorf("expire stale open runs: %w", err)
	}
	if err := s.runWorkflowReconciliation(ctx); err != nil {
		return fmt.Errorf("reconcile workflow runs: %w", err)
	}
	if webhookHandoffErr != nil {
		return fmt.Errorf("handoff ci/cd webhook deliveries: %w", webhookHandoffErr)
	}
	return nil
}

// runReapExpiredAWSFreshnessClaims reclaims AWS freshness triggers stranded
// at 'claimed' past their lease back to 'queued' (#4576). It is a no-op when
// AWS freshness claiming is not configured, mirroring the other freshness
// handoff run* helpers' guard.
func (s Service) runReapExpiredAWSFreshnessClaims(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.AWSFreshnessTriggers == nil {
		return nil
	}
	startedAt := time.Now()
	reclaimed, err := s.AWSFreshnessTriggers.ReapExpiredTriggerClaims(ctx, s.now().UTC(), s.awsFreshnessReapLimit())
	if err != nil {
		s.recordAWSFreshnessReap(ctx, FreshnessReapObservation{
			Outcome:  freshnessReapOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	if len(reclaimed) > 0 && s.Logger != nil {
		s.Logger.Warn(
			"reclaimed AWS freshness triggers stranded at 'claimed'",
			"reclaimed_count", len(reclaimed),
		)
	}
	for _, trigger := range reclaimed {
		s.recordAWSFreshnessEvent(ctx, trigger.Kind, awsFreshnessActionReclaimed)
	}
	s.recordAWSFreshnessReap(ctx, FreshnessReapObservation{
		Outcome:        freshnessReapOutcomeSuccess,
		Duration:       time.Since(startedAt),
		ReclaimedCount: len(reclaimed),
	})
	return nil
}

// runReapExpiredGCPFreshnessClaims is runReapExpiredAWSFreshnessClaims's GCP
// counterpart, mirroring the identical AWS/GCP freshness trigger shape
// (#4576).
func (s Service) runReapExpiredGCPFreshnessClaims(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.GCPFreshnessTriggers == nil {
		return nil
	}
	startedAt := time.Now()
	reclaimed, err := s.GCPFreshnessTriggers.ReapExpiredTriggerClaims(ctx, s.now().UTC(), s.gcpFreshnessReapLimit())
	if err != nil {
		s.recordGCPFreshnessReap(ctx, FreshnessReapObservation{
			Outcome:  freshnessReapOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	if len(reclaimed) > 0 && s.Logger != nil {
		s.Logger.Warn(
			"reclaimed GCP freshness triggers stranded at 'claimed'",
			"reclaimed_count", len(reclaimed),
		)
	}
	for _, trigger := range reclaimed {
		s.recordGCPFreshnessEvent(ctx, trigger.Kind, gcpFreshnessActionReclaimed)
	}
	s.recordGCPFreshnessReap(ctx, FreshnessReapObservation{
		Outcome:        freshnessReapOutcomeSuccess,
		Duration:       time.Since(startedAt),
		ReclaimedCount: len(reclaimed),
	})
	return nil
}

// runReapExpiredIncidentFreshnessClaims reclaims incident freshness triggers
// stranded at 'claimed' past their lease back to 'queued' (#9379). It is a
// no-op when incident freshness claiming is not configured, mirroring the
// other freshness handoff run* helpers' guard.
func (s Service) runReapExpiredIncidentFreshnessClaims(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.IncidentFreshnessTriggers == nil {
		return nil
	}
	startedAt := time.Now()
	reclaimed, err := s.IncidentFreshnessTriggers.ReapExpiredTriggerClaims(ctx, s.now().UTC(), s.awsFreshnessReapLimit())
	if err != nil {
		s.recordIncidentFreshnessReap(ctx, FreshnessReapObservation{
			Outcome:  freshnessReapOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	if len(reclaimed) > 0 && s.Logger != nil {
		s.Logger.Warn(
			"reclaimed incident freshness triggers stranded at 'claimed'",
			"reclaimed_count", len(reclaimed),
		)
	}
	s.recordIncidentFreshnessReap(ctx, FreshnessReapObservation{
		Outcome:        freshnessReapOutcomeSuccess,
		Duration:       time.Since(startedAt),
		ReclaimedCount: len(reclaimed),
	})
	return nil
}

// runSemanticProviderClaims drains the egress-gated semantic-provider execution
// worker when one is configured and claims are enabled. The worker re-checks
// semantic egress fail-closed before any provider dispatch and, with the default
// disabled client, performs no outbound provider traffic.
func (s Service) runSemanticProviderClaims(ctx context.Context) error {
	if s.Config.DeploymentMode != deploymentModeActive || !s.Config.ClaimsEnabled || s.SemanticProviderWorker == nil {
		return nil
	}
	return s.SemanticProviderWorker.Run(ctx)
}

func (s Service) runReapExpiredClaims(ctx context.Context) error {
	startedAt := time.Now()
	claims, err := s.Store.ReapExpiredClaims(
		ctx,
		s.now().UTC(),
		s.Config.ExpiredClaimLimit,
		s.Config.ExpiredClaimRequeueDelay,
	)
	if err != nil {
		s.recordReap(ctx, ReapObservation{
			Outcome:  reaperOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	s.recordReap(ctx, ReapObservation{
		Outcome:    reaperOutcomeSuccess,
		Duration:   time.Since(startedAt),
		ReapedRows: len(claims),
	})
	return nil
}

func (s Service) runRetireUnclaimedNonClaimingWorkItems(ctx context.Context) error {
	startedAt := time.Now()
	retired, err := s.Store.RetireUnclaimedNonClaimingWorkItems(ctx, s.now().UTC())
	if err != nil {
		return err
	}
	if retired > 0 && s.Logger != nil {
		s.Logger.Info(
			"retired unclaimed pending work items for non-claiming collector instances",
			"retired_items", retired,
			"duration_ms", time.Since(startedAt).Milliseconds(),
		)
	}
	return nil
}

func (s Service) runExpireStaleOpenRuns(ctx context.Context) error {
	startedAt := time.Now()
	expired, err := s.Store.ExpireStaleOpenRuns(ctx, s.now().UTC(), s.Config.MaxOpenRunAge)
	if err != nil {
		s.recordStaleRunExpiry(ctx, StaleRunExpiryObservation{
			Outcome:  staleRunExpiryOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	runs := make(map[string]struct{}, len(expired))
	for _, item := range expired {
		runs[item.RunID] = struct{}{}
	}
	s.recordStaleRunExpiry(ctx, StaleRunExpiryObservation{
		Outcome:      staleRunExpiryOutcomeSuccess,
		Duration:     time.Since(startedAt),
		ExpiredRuns:  len(runs),
		ExpiredItems: len(expired),
	})
	if len(expired) > 0 && s.Logger != nil {
		s.Logger.Warn(
			"expired stale open runs past the max open run age",
			"expired_runs", len(runs),
			"expired_items", len(expired),
		)
	}
	return nil
}

func (s Service) runWorkflowReconciliation(ctx context.Context) error {
	startedAt := time.Now()
	reconciledRuns, err := s.Store.ReconcileWorkflowRuns(ctx, s.now().UTC())
	if err != nil {
		s.recordRunReconciliation(ctx, RunReconciliationObservation{
			Outcome:  runReconcileOutcomeError,
			Duration: time.Since(startedAt),
		})
		return err
	}
	s.recordRunReconciliation(ctx, RunReconciliationObservation{
		Outcome:        runReconcileOutcomeSuccess,
		Duration:       time.Since(startedAt),
		ReconciledRuns: reconciledRuns,
	})
	return nil
}

// runPlanningLoop runs desired-state reconciliation plus derived-scope
// planning on every tick until ctx ends or a pass fails (#13137). Passes run
// synchronously, so at most one is ever in flight and ticks that arrive
// during a slow plan coalesce on the ticker channel instead of piling up,
// mirroring startWorkItemRetention. A pass error that surfaces after ctx is
// already done reports a shutdown this loop did not cause (a parent cancel or
// the sibling loop's fail-fast cancel), so the loop exits cleanly and lets
// that shutdown — or the sibling's error — win.
func (s Service) runPlanningLoop(ctx context.Context, ticker *time.Ticker) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.runReconcile(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("reconcile collector instances: %w", err)
			}
		}
	}
}

// runMaintenanceLoop runs expired-claim reaping plus freshness handoffs on
// the reap ticker and workflow-run reconciliation on its dedicated ticker
// until ctx ends or a pass fails (#13137). Like runPlanningLoop it runs one
// pass at a time with coalescing ticks, and a pass error after ctx ends is a
// shutdown racing the pass, not a failure.
func (s Service) runMaintenanceLoop(ctx context.Context, reapTicker, runReconcileTicker *time.Ticker) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tickerChan(reapTicker):
			if err := s.runActiveMaintenance(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		case <-tickerChan(runReconcileTicker):
			if err := s.runWorkflowReconciliation(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("reconcile workflow runs: %w", err)
			}
		}
	}
}

// runActiveSteadyState runs the planning and maintenance loops on separate
// goroutines so a slow derived-scope plan can never starve expired-claim
// reaping or workflow-run reconciliation (#13137). The first loop error
// cancels the sibling immediately and, after both loops exit, is the error
// Run returns; a clean parent cancel returns nil. Both loops always exit
// before this returns, so Run never leaks a goroutine.
func (s Service) runActiveSteadyState(
	ctx context.Context,
	reconcileTicker, reapTicker, runReconcileTicker *time.Ticker,
) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := s.runPlanningLoop(runCtx, reconcileTicker); err != nil {
			errCh <- err
			cancelRun()
		}
	}()
	go func() {
		defer wg.Done()
		if err := s.runMaintenanceLoop(runCtx, reapTicker, runReconcileTicker); err != nil {
			errCh <- err
			cancelRun()
		}
	}()
	wg.Wait()
	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}
