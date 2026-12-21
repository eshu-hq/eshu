// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"fmt"
	"sync"
	"time"
)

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
