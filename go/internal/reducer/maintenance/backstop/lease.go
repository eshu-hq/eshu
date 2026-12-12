// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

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
		slog.String("domain", LeaseDomain),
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
	r.Logger.Warn("release relationship backstop shard lease failed; the lease may stay held until its TTL", attrs...)
}

// startShardHeartbeat renews shardID's lease at LeaseTTL/2 until the
// returned stop function runs. A failed or refused renewal cancels
// workCtx with ErrLeaseLost and is returned by the stop function so
// runShard still reports ErrLeaseLost if the parent context canceled
// first. Each renewal runs on the bounded shutdown-surviving claim
// context, so stop waits for one in flight instead of abandoning it
// mid-statement (#12560).
func (r *Runner) startShardHeartbeat(
	workCtx context.Context,
	cancelWork context.CancelCauseFunc,
	cfg Config,
	shardID int,
) func() error {
	heartbeatCtx, cancelHeartbeat := context.WithCancel(workCtx)
	heartbeatDone := make(chan struct{})
	var leaseErr error
	go func() {
		defer close(heartbeatDone)
		ticks := r.heartbeatTicks
		if ticks == nil {
			ticker := time.NewTicker(max(cfg.LeaseTTL/2, time.Millisecond))
			defer ticker.Stop()
			ticks = ticker.C
		}
		for {
			select {
			case <-heartbeatCtx.Done():
				return
			case <-ticks:
				// select picks at random among ready cases, so a stop
				// can be ready beside the tick: re-check it so no
				// renewal starts after stop.
				if heartbeatCtx.Err() != nil {
					return
				}
				renewed, renewErr := r.claimShardLease(heartbeatCtx, cfg, shardID)
				// A renewal error that lands after stop is logged and
				// dropped: no error class proves the lease was lost and the
				// owner-scoped release follows. A refusal is always
				// reported, even after stop: it means another owner
				// holds the shard, and stop returns the recorded
				// ErrLeaseLost so the caller chooses lease_lost over
				// success even if shutdown canceled workCtx first (#12560).
				if renewErr != nil && heartbeatCtx.Err() != nil {
					telemetry.LogDroppedLeaseRenewalError(heartbeatCtx, r.Logger, telemetry.PhaseReduction,
						LeaseDomain, shardID, cfg.ShardCount, cfg.Owner, renewErr)
					return
				}
				if renewErr != nil || !renewed {
					if renewErr != nil {
						leaseErr = fmt.Errorf("%w (shard=%d owner=%s): %w", ErrLeaseLost, shardID, cfg.Owner, renewErr)
					} else {
						leaseErr = fmt.Errorf("%w (shard=%d owner=%s renewed=false)", ErrLeaseLost, shardID, cfg.Owner)
					}
					if r.Logger != nil {
						attrs := []any{
							telemetry.EventAttr("relationship_backstop.lease_lost"),
							slog.String("domain", LeaseDomain),
							slog.Int("shard_id", shardID),
							slog.String("lease_owner", cfg.Owner),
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
	return func() error {
		cancelHeartbeat()
		<-heartbeatDone
		return leaseErr
	}
}
