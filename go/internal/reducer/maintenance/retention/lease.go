// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// PartitionLeaseManager manages cluster-wide single-owner partition leases for
// generation retention (#10792). It mirrors sharedintent.PartitionLeaseManager
// locally so this leaf never imports the reducer root package.
type PartitionLeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

const (
	generationRetentionLeaseDomain         = "generation_retention"
	generationRetentionLeasePartitionID    = 0
	generationRetentionLeasePartitionCount = 1

	// defaultGenerationRetentionLeaseTTL bounds crash failover while a renewal
	// heartbeat keeps active long passes from losing ownership mid-cycle (#10792).
	defaultGenerationRetentionLeaseTTL = 5 * time.Minute

	// generationRetentionLeaseReleaseTimeout bounds the lease release that runs
	// after the pass context is canceled, matching orphan.Runner (#6747 shape A).
	generationRetentionLeaseReleaseTimeout = 10 * time.Second
)

func (c Config) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultGenerationRetentionLeaseTTL
	}
	return c.LeaseTTL
}

// acquirePartitionLease claims the single-owner retention partition lease when
// LeaseManager is wired. On success it starts a TTL/2 renewal heartbeat and
// returns a release function that stops the heartbeat and releases the lease
// using context.WithoutCancel so a canceled pass never strands the lease.
func (r *Runner) acquirePartitionLease(ctx context.Context) (bool, func(), error) {
	if r.LeaseManager == nil {
		return true, func() {}, nil
	}
	ttl := r.Config.leaseTTL()
	claimed, err := r.LeaseManager.ClaimPartitionLease(
		ctx,
		generationRetentionLeaseDomain,
		generationRetentionLeasePartitionID,
		generationRetentionLeasePartitionCount,
		r.Config.LeaseOwner,
		ttl,
	)
	if err != nil {
		return false, nil, fmt.Errorf("claim generation retention lease: %w", err)
	}
	if !claimed {
		r.recordLeaseContended(ctx)
		return false, func() {}, nil
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	go r.renewPartitionLeaseLoop(hbCtx, hbDone, ttl)

	release := func() {
		hbCancel()
		<-hbDone
		releaseCtx, releaseCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			generationRetentionLeaseReleaseTimeout,
		)
		defer releaseCancel()
		if err := r.LeaseManager.ReleasePartitionLease(
			releaseCtx,
			generationRetentionLeaseDomain,
			generationRetentionLeasePartitionID,
			generationRetentionLeasePartitionCount,
			r.Config.LeaseOwner,
		); err != nil && r.Logger != nil {
			r.Logger.WarnContext(
				releaseCtx,
				"generation retention partition lease release failed; the lease expires on its TTL",
				slog.Int("partition_id", generationRetentionLeasePartitionID),
				slog.Int("partition_count", generationRetentionLeasePartitionCount),
				slog.String("lease_owner", r.Config.LeaseOwner),
				slog.Float64(telemetry.LogKeyLeaseTTLSeconds, ttl.Seconds()),
				log.Err(err),
				telemetry.PhaseAttr(telemetry.PhaseReduction),
			)
		}
	}
	return true, release, nil
}

func (r *Runner) renewPartitionLeaseLoop(ctx context.Context, done chan struct{}, ttl time.Duration) {
	defer close(done)
	interval := ttl / 2
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewed, err := r.LeaseManager.ClaimPartitionLease(
				ctx,
				generationRetentionLeaseDomain,
				generationRetentionLeasePartitionID,
				generationRetentionLeasePartitionCount,
				r.Config.LeaseOwner,
				ttl,
			)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if r.Logger != nil {
					r.Logger.WarnContext(
						ctx,
						"generation retention partition lease renewal failed",
						slog.Int("partition_id", generationRetentionLeasePartitionID),
						slog.Int("partition_count", generationRetentionLeasePartitionCount),
						slog.String("lease_owner", r.Config.LeaseOwner),
						slog.Float64(telemetry.LogKeyLeaseTTLSeconds, ttl.Seconds()),
						log.Err(err),
						telemetry.PhaseAttr(telemetry.PhaseReduction),
					)
				}
				continue
			}
			if !renewed && r.Logger != nil {
				r.Logger.WarnContext(
					ctx,
					"generation retention partition lease lost during renewal",
					slog.Int("partition_id", generationRetentionLeasePartitionID),
					slog.Int("partition_count", generationRetentionLeasePartitionCount),
					slog.String("lease_owner", r.Config.LeaseOwner),
					slog.Float64(telemetry.LogKeyLeaseTTLSeconds, ttl.Seconds()),
					telemetry.PhaseAttr(telemetry.PhaseReduction),
				)
			}
		}
	}
}

func (r *Runner) recordLeaseContended(ctx context.Context) {
	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"generation retention partition lease held by another owner",
		slog.Int("partition_id", generationRetentionLeasePartitionID),
		slog.Int("partition_count", generationRetentionLeasePartitionCount),
		slog.String("lease_owner", r.Config.LeaseOwner),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}
