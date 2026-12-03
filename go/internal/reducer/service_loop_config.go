// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const defaultFallbackPollInterval = 3 * time.Second

// WorkWakeSource supplies coalesced push-wake signals from PostgreSQL
// LISTEN/NOTIFY (#11941). Nil disables push-wake and keeps legacy polling.
type WorkWakeSource interface {
	Run(ctx context.Context) error
	Wake() <-chan struct{}
}

// batchClaimSize bounds batch claims so workers receive fresh leases only when
// they are ready to start heartbeating work.
func (s Service) batchClaimSize() int {
	if s.BatchClaimSize > 0 {
		return s.BatchClaimSize
	}
	n := s.Workers * 4
	if n > 64 {
		n = 64
	}
	if n < 4 {
		n = 4
	}
	return n
}

// batchPrefetchDepth bounds the lookahead buffer between the claimer and the
// workers (#10867). Non-positive disables the buffer and preserves today's
// idle-only claiming. A positive depth is capped by the claim size so one
// ClaimBatch call can never hand out more than it asked for; each call is
// further bounded by free buffer slots only (stale idle credits would
// over-claim).
func (s Service) batchPrefetchDepth() int {
	if s.BatchPrefetchDepth <= 0 {
		return 0
	}
	if cap := s.batchClaimSize(); s.BatchPrefetchDepth > cap {
		return cap
	}
	return s.BatchPrefetchDepth
}

// pollInterval returns the idle wait between empty claim attempts.
func (s Service) pollInterval() time.Duration {
	if s.PollInterval <= 0 {
		return defaultPollInterval
	}

	return s.PollInterval
}

// wait sleeps through the configured hook so tests and runtimes share the same
// cancellation behavior.
func (s Service) wait(ctx context.Context, interval time.Duration) error {
	if s.Wait != nil {
		return s.Wait(ctx, interval)
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s Service) fallbackPollInterval() time.Duration {
	if s.FallbackPollInterval > 0 {
		return s.FallbackPollInterval
	}
	return defaultFallbackPollInterval
}

func (s Service) startWorkWake(ctx context.Context, wg *sync.WaitGroup) {
	if s.WorkWake == nil || s.MaintenanceOnly {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.WorkWake.Run(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.WarnContext(ctx, "reducer work wake listener stopped", slog.String("error", err.Error()))
		}
	}()
}

// waitForWork waits for new reducer work. When WorkWake is nil it preserves
// legacy PollInterval sleeping. When WorkWake is wired it wakes immediately on
// push-wake notifications and uses FallbackPollInterval (2s–5s) as a liveness
// safety net, recording eshu_dp_work_wake_fallback_polls_total when the safety
// timer fires.
func (s Service) waitForWork(ctx context.Context) error {
	if s.WorkWake == nil {
		return s.wait(ctx, s.pollInterval())
	}
	interval := s.fallbackPollInterval()
	wakeCh := s.WorkWake.Wake()

	if s.Wait != nil {
		sleepCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		woken := make(chan struct{}, 1)
		go func() {
			select {
			case <-wakeCh:
				select {
				case woken <- struct{}{}:
				default:
				}
				cancel()
			case <-sleepCtx.Done():
			}
		}()
		err := s.Wait(sleepCtx, interval)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-woken:
			return nil
		default:
		}
		if err != nil {
			return err
		}
		s.recordWorkWakeFallbackPoll(ctx)
		return nil
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-wakeCh:
		return nil
	case <-timer.C:
		s.recordWorkWakeFallbackPoll(ctx)
		return nil
	}
}

func (s Service) recordWorkWakeFallbackPoll(ctx context.Context) {
	if s.Instruments != nil && s.Instruments.WorkWakeFallbackPolls != nil {
		s.Instruments.WorkWakeFallbackPolls.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", "reducer"),
		))
	}
}
