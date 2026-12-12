// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

var errCodeCallLeaseHeartbeatRejected = errors.New("code call partition lease heartbeat rejected")

// Lease claim and release bounds (#12560, mirroring the repo-dependency
// runner's #12508 fix): every claim, renewal, and release runs on a context
// that survives shutdown cancellation, bounded at 10s. A stalled database
// can delay shutdown by up to 20s (10s claim + 10s release).
const (
	codeCallLeaseClaimTimeout   = 10 * time.Second
	codeCallLeaseReleaseTimeout = 10 * time.Second
)

// claimPartitionLease claims or renews one partition lease on a
// shutdown-surviving context bounded by codeCallLeaseClaimTimeout.
func (r *Runner) claimPartitionLease(ctx context.Context, partitionID, partitionCount int) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codeCallLeaseClaimTimeout)
	defer cancel()
	return r.LeaseManager.ClaimPartitionLease(
		claimCtx,
		reducercontract.DomainCodeCalls,
		partitionID,
		partitionCount,
		r.Config.leaseOwner(),
		r.Config.leaseTTL(),
	)
}

// acquireCycleLease claims the partition lease for one cycle and records
// the claim duration from claimStart. The claim ignores cancellation, so it
// never starts once ctx is done. Every claim error is followed by an
// owner-scoped release: a claim can return granted=true together with an
// error after committing (#12560).
func (r *Runner) acquireCycleLease(ctx context.Context, claimStart time.Time, partitionID, partitionCount int) (bool, error) {
	if ctx.Err() != nil {
		return false, fmt.Errorf("claim code call lease: %w", ctx.Err())
	}
	claimed, err := r.claimPartitionLease(ctx, partitionID, partitionCount)
	if r.Instruments != nil {
		r.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
			attribute.String("queue", "code_calls"),
		))
	}
	if err != nil {
		claimErr := fmt.Errorf("claim code call lease: %w", err)
		r.releasePartitionLease(ctx, partitionID, partitionCount, claimErr)
		return false, claimErr
	}
	return claimed, nil
}

// releasePartitionLease releases one partition lease on a
// shutdown-surviving context bounded by codeCallLeaseReleaseTimeout.
// claimErr is the claim error that triggered the release, or nil at cycle
// exit. Since ReleasePartitionLease begins its transaction on this
// context, its COMMIT is bounded by the same 10s.
func (r *Runner) releasePartitionLease(ctx context.Context, partitionID, partitionCount int, claimErr error) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codeCallLeaseReleaseTimeout)
	defer cancel()
	err := r.LeaseManager.ReleasePartitionLease(
		releaseCtx, reducercontract.DomainCodeCalls, partitionID, partitionCount, r.Config.leaseOwner(),
	)
	if err == nil || r.Logger == nil {
		return
	}
	attrs := []any{
		log.Domain(reducercontract.DomainCodeCalls),
		slog.Int("partition_id", partitionID),
		slog.Int("partition_count", partitionCount),
		slog.String("lease_owner", r.Config.leaseOwner()),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
		log.Err(err),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	}
	if claimErr != nil {
		attrs = append(attrs,
			slog.String("release_trigger", "claim_error"),
			slog.String("claim_error", claimErr.Error()))
	} else {
		attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
	}
	r.Logger.WarnContext(releaseCtx, "code call partition lease release failed; the lease may stay held until its TTL", attrs...)
}

type codeCallLeaseHeartbeatStop func() error

func (r *Runner) leaseHeartbeatInterval() time.Duration {
	interval := r.Config.leaseTTL() / 2
	if interval <= 0 {
		return time.Second
	}
	return interval
}

func (r *Runner) startLeaseHeartbeat(
	ctx context.Context,
	partitionID int,
	partitionCount int,
) (context.Context, codeCallLeaseHeartbeatStop) {
	heartbeatCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)

	go func() {
		ticker := time.NewTicker(r.leaseHeartbeatInterval())
		defer ticker.Stop()

		var heartbeatErr error
		recordFailure := func(err error) {
			if heartbeatErr != nil {
				return
			}
			heartbeatErr = fmt.Errorf("heartbeat code call lease: %w", err)
			r.logLeaseHeartbeatFailure(heartbeatCtx, heartbeatErr)
			cancel()
		}
		for {
			select {
			case <-heartbeatCtx.Done():
				done <- heartbeatErr
				return
			case <-ticker.C:
				// select picks at random among ready cases, so a stop
				// can be ready beside the tick. Re-check it so no
				// renewal starts after stop; an in-flight renewal
				// completes on its bounded context and stop waits.
				select {
				case <-heartbeatCtx.Done():
					done <- heartbeatErr
					return
				default:
				}
				claimed, err := r.claimPartitionLease(heartbeatCtx, partitionID, partitionCount)
				if err != nil {
					// stop ran (or the parent was cancelled) while this
					// renewal was in flight: the cycle has finished and
					// its unconditional owner-scoped release follows,
					// and no error class proves the lease was lost, so
					// drop a late error after logging it (#12606).
					// A refusal is never dropped: it can only mean
					// another owner holds the lease (stop waits for
					// this renewal before the release runs), so the
					// cycle's writes ran without it (#12560).
					if heartbeatCtx.Err() != nil {
						telemetry.LogDroppedLeaseRenewalError(heartbeatCtx, r.Logger, telemetry.PhaseReduction,
							string(reducercontract.DomainCodeCalls), partitionID, partitionCount, r.Config.leaseOwner(), err)
						done <- heartbeatErr
						return
					}
					recordFailure(err)
					continue
				}
				if !claimed {
					recordFailure(errCodeCallLeaseHeartbeatRejected)
				}
			}
		}
	}()

	var once sync.Once
	var heartbeatErr error
	return heartbeatCtx, func() error {
		once.Do(func() {
			cancel()
			heartbeatErr = <-done
		})
		return heartbeatErr
	}
}

func (r *Runner) logLeaseHeartbeatFailure(ctx context.Context, heartbeatErr error) {
	if r.Logger == nil {
		return
	}

	logAttrs := make([]any, 0, 6)
	for _, attr := range telemetry.DomainAttrs(string(reducercontract.DomainCodeCalls), "") {
		logAttrs = append(logAttrs, attr)
	}
	logAttrs = append(
		logAttrs,
		log.Queue("code_calls"),
		slog.Duration("heartbeat_interval", r.leaseHeartbeatInterval()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
		telemetry.FailureClassAttr("lease_heartbeat_failure"),
		log.Err(heartbeatErr),
	)
	r.Logger.ErrorContext(ctx, "code call projection lease heartbeat failed", logAttrs...)
}
