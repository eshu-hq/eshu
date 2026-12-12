// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// errSharedProjectionLeaseHeartbeatRejected signals that a partition lease
// heartbeat renewal was rejected (another worker won the lease), matching
// the sibling code-calls lane's rejection error (#4449).
var errSharedProjectionLeaseHeartbeatRejected = errors.New("shared projection partition lease heartbeat rejected")

// Lease claim and release bounds (#12560, mirroring the repo-dependency
// runner's #12508 fix): every claim, renewal, and release runs on a context
// that survives shutdown cancellation, bounded at 10s, so a claim Postgres
// commits after the client stops waiting is always learned about and
// released instead of stranding the partition until its TTL. A stalled
// database can delay shutdown by up to 20s (10s claim + 10s release).
const (
	sharedProjectionLeaseClaimTimeout   = 10 * time.Second
	sharedProjectionLeaseReleaseTimeout = 10 * time.Second
)

// claimSharedPartitionLease claims or renews cfg's partition lease on a
// shutdown-surviving context bounded by sharedProjectionLeaseClaimTimeout.
func claimSharedPartitionLease(
	ctx context.Context,
	leaseManager sharedintent.PartitionLeaseManager,
	cfg PartitionProcessorConfig,
) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedProjectionLeaseClaimTimeout)
	defer cancel()
	return leaseManager.ClaimPartitionLease(
		claimCtx, cfg.Domain, cfg.PartitionID, cfg.PartitionCount,
		cfg.LeaseOwner, cfg.LeaseTTL,
	)
}

// releaseSharedPartitionLease releases cfg's partition lease on a
// shutdown-surviving context bounded by
// sharedProjectionLeaseReleaseTimeout. claimErr is the claim error that
// triggered the release, or nil at cycle exit; a failed release logs it
// beside the same domain and partition fields so an operator can tie the
// two lines together. Since ReleasePartitionLease begins its transaction
// on this context, its COMMIT is bounded by the same 10s.
func releaseSharedPartitionLease(
	ctx context.Context,
	leaseManager sharedintent.PartitionLeaseManager,
	cfg PartitionProcessorConfig,
	claimErr error,
) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedProjectionLeaseReleaseTimeout)
	defer cancel()
	err := leaseManager.ReleasePartitionLease(
		releaseCtx, cfg.Domain, cfg.PartitionID, cfg.PartitionCount, cfg.LeaseOwner,
	)
	if err == nil || cfg.Logger == nil {
		return
	}
	attrs := []any{
		log.Domain(cfg.Domain),
		slog.Int("partition_id", cfg.PartitionID),
		slog.Int("partition_count", cfg.PartitionCount),
		slog.String("lease_owner", cfg.LeaseOwner),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, cfg.LeaseTTL.Seconds()),
		log.Err(err),
		telemetry.PhaseAttr(telemetry.PhaseShared),
	}
	if claimErr != nil {
		attrs = append(attrs,
			slog.String("release_trigger", "claim_error"),
			slog.String("claim_error", claimErr.Error()))
	} else {
		attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
	}
	cfg.Logger.WarnContext(releaseCtx, "shared projection partition lease release failed; the lease may stay held until its TTL", attrs...)
}

type sharedProjectionLeaseHeartbeatStop func() error

// sharedProjectionLeaseHeartbeatInterval derives the renewal interval from
// the lease TTL, matching the sibling code-calls and repo-dependency
// projection lanes (TTL/2). A non-positive TTL falls back to one second so a
// misconfigured TTL cannot spin the renewal ticker.
func sharedProjectionLeaseHeartbeatInterval(leaseTTL time.Duration) time.Duration {
	interval := leaseTTL / 2
	if interval <= 0 {
		return time.Second
	}
	return interval
}

// startSharedProjectionLeaseHeartbeat renews cfg's partition lease at
// TTL/2 for the lifetime of one ProcessPartitionOnce cycle. Without this,
// ProcessPartitionOnce claims the lease once and holds it passively through
// selection/retract/edge-write/mark-completed; a slow backend or large
// partition whose processing exceeds the lease TTL lets the lease be
// reclaimed by another worker while the original holder is still writing,
// causing a double-write (#4449). The returned context is cancelled if a
// renewal fails or is rejected, so downstream work in the same cycle
// observes the loss of the lease instead of continuing to write under it.
func startSharedProjectionLeaseHeartbeat(
	ctx context.Context,
	cfg PartitionProcessorConfig,
	leaseManager sharedintent.PartitionLeaseManager,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (context.Context, sharedProjectionLeaseHeartbeatStop) {
	heartbeatCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)

	go func() {
		ticker := time.NewTicker(sharedProjectionLeaseHeartbeatInterval(cfg.LeaseTTL))
		defer ticker.Stop()

		var heartbeatErr error
		recordFailure := func(err error) {
			if heartbeatErr != nil {
				return
			}
			heartbeatErr = fmt.Errorf("heartbeat shared projection partition lease: %w", err)
			recordSharedProjectionLeaseHeartbeatMissed(heartbeatCtx, cfg, instruments, logger, heartbeatErr)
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
				// renewal starts after stop was requested; a renewal
				// already in flight runs to completion on its bounded
				// shutdown-surviving context, and stop waits for it.
				select {
				case <-heartbeatCtx.Done():
					done <- heartbeatErr
					return
				default:
				}
				claimed, err := claimSharedPartitionLease(heartbeatCtx, leaseManager, cfg)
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
						telemetry.LogDroppedLeaseRenewalError(heartbeatCtx, logger, telemetry.PhaseShared,
							cfg.Domain, cfg.PartitionID, cfg.PartitionCount, cfg.LeaseOwner, err)
						done <- heartbeatErr
						return
					}
					recordFailure(err)
					continue
				}
				if !claimed {
					recordFailure(errSharedProjectionLeaseHeartbeatRejected)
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

func recordSharedProjectionLeaseHeartbeatMissed(
	ctx context.Context,
	cfg PartitionProcessorConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	heartbeatErr error,
) {
	if instruments != nil {
		instruments.SharedProjectionPartitionHeartbeatMissed.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrDomain(cfg.Domain),
		))
	}
	if logger == nil {
		return
	}

	logAttrs := make([]any, 0, 7)
	for _, attr := range telemetry.DomainAttrs(cfg.Domain, "") {
		logAttrs = append(logAttrs, attr)
	}
	logAttrs = append(
		logAttrs,
		log.Queue("shared_projection"),
		slog.Int("partition_id", cfg.PartitionID),
		slog.Int("partition_count", cfg.PartitionCount),
		slog.Duration("heartbeat_interval", sharedProjectionLeaseHeartbeatInterval(cfg.LeaseTTL)),
		telemetry.PhaseAttr(telemetry.PhaseShared),
		telemetry.FailureClassAttr("lease_heartbeat_failure"),
		log.Err(heartbeatErr),
	)
	logger.ErrorContext(ctx, "shared projection partition lease heartbeat failed", logAttrs...)
}
