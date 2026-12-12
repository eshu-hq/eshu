// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// errGenerationRetentionLeaseLost marks a pass whose partition lease renewal
// returned false (another owner took the lease) or failed with a non-cancel
// error (ownership can no longer be confirmed before TTL expiry). The heartbeat
// cancels the pass context with this cause so in-flight pruning and post-prune
// sweeps stop immediately instead of violating single-owner exclusion (#10792, #4449).
var errGenerationRetentionLeaseLost = errors.New("generation retention partition lease lost during renewal")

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

	// generationRetentionLeaseRenewMaxTimeout caps each individual renewal RPC
	// so a hung database call cannot stall the heartbeat past lease_expires_at
	// while keeping the pass context alive (#10792).
	generationRetentionLeaseRenewMaxTimeout = 15 * time.Second
)

func generationRetentionLeaseRenewTimeout(interval time.Duration) time.Duration {
	timeout := interval / 2
	if timeout <= 0 {
		timeout = interval
	}
	return min(timeout, generationRetentionLeaseRenewMaxTimeout)
}

func (c Config) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultGenerationRetentionLeaseTTL
	}
	return c.LeaseTTL
}

// acquirePartitionLease claims the single-owner retention partition lease when
// LeaseManager is wired. On success it derives a cancel-on-lease-loss pass
// context, starts a TTL/2 renewal heartbeat, and returns a release function
// that stops the heartbeat and releases the lease using context.WithoutCancel
// so a canceled pass never strands the lease.
func (r *Runner) acquirePartitionLease(ctx context.Context) (context.Context, bool, func(), error) {
	if r.LeaseManager == nil {
		return ctx, true, func() {}, nil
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
		return nil, false, nil, fmt.Errorf("claim generation retention lease: %w", err)
	}
	if !claimed {
		r.recordLeaseContended(ctx)
		return nil, false, func() {}, nil
	}

	passCtx, cancelPass := context.WithCancelCause(ctx)
	hbCtx, hbCancel := context.WithCancel(passCtx)
	hbDone := make(chan struct{})
	go r.renewPartitionLeaseLoop(hbCtx, cancelPass, hbDone, ttl)

	release := func() {
		hbCancel()
		<-hbDone
		lost := generationRetentionLeaseLost(passCtx)
		cancelPass(nil)
		if lost {
			return
		}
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
				"generation retention partition lease release failed; the lease may stay held until its TTL",
				slog.Int("partition_id", generationRetentionLeasePartitionID),
				slog.Int("partition_count", generationRetentionLeasePartitionCount),
				slog.String("lease_owner", r.Config.LeaseOwner),
				slog.Float64(telemetry.LogKeyLeaseTTLSeconds, ttl.Seconds()),
				log.Err(err),
				telemetry.PhaseAttr(telemetry.PhaseReduction),
			)
		}
	}
	return passCtx, true, release, nil
}

func (r *Runner) renewPartitionLeaseLoop(
	ctx context.Context,
	cancelPass context.CancelCauseFunc,
	done chan struct{},
	ttl time.Duration,
) {
	defer close(done)
	interval := ttl / 2
	if interval <= 0 {
		return
	}
	renewTimeout := generationRetentionLeaseRenewTimeout(interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewCtx, renewCancel := context.WithTimeout(ctx, renewTimeout)
			renewed, err := r.LeaseManager.ClaimPartitionLease(
				renewCtx,
				generationRetentionLeaseDomain,
				generationRetentionLeasePartitionID,
				generationRetentionLeasePartitionCount,
				r.Config.LeaseOwner,
				ttl,
			)
			renewCancel()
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
				cancelPass(errGenerationRetentionLeaseLost)
				return
			}
			if !renewed {
				if r.Logger != nil {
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
				cancelPass(errGenerationRetentionLeaseLost)
				return
			}
		}
	}
}

func generationRetentionLeaseLost(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errGenerationRetentionLeaseLost)
}

func (r *Runner) runPostPruneSweeps(ctx context.Context, policy Policy) error {
	if generationRetentionLeaseLost(ctx) {
		return fmt.Errorf("prune superseded generations: %w", errGenerationRetentionLeaseLost)
	}
	// The orphan sweep runs after the prune transaction has ended, so it
	// never holds or waits on a retention scope lock, and it runs even when
	// the prune failed: it depends on neither the prune nor its key indexes.
	// On that same poll cadence, the catalog-only size census runs (#10874)
	// followed immediately by at most one online PK reindex (#11944 Stage 2).
	if r.sweepSearchIndexPollDue(ctx) {
		r.sweepOrphans(ctx, policy.SearchIndexPredeleteDeadline, policy.SearchIndexPredeleteRowCap)
		if generationRetentionLeaseLost(ctx) {
			return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
		}
		partitionSizes, censusOK := r.censusPartitionSizesIfDue(ctx, true)
		if generationRetentionLeaseLost(ctx) {
			return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
		}
		r.reindexSearchIndexPartitionIfDue(ctx, policy, partitionSizes, censusOK)
		if generationRetentionLeaseLost(ctx) {
			return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
		}
	}
	// The superseded sweep (#8231) follows the orphan sweep under its own
	// flag and cadence, still outside the prune transaction.
	r.sweepSupersededIfDue(ctx, policy.SearchIndexPredeleteDeadline, policy.SearchIndexPredeleteRowCap)
	if generationRetentionLeaseLost(ctx) {
		return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
	}
	// The relationship sweep (#10823) takes its census on every pass it is due,
	// and deletes only when the policy enables it.
	r.sweepRelationshipsIfDue(ctx, policy)
	if generationRetentionLeaseLost(ctx) {
		return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
	}
	// The container-image support-set GC (#12152) takes its unreferenced-set
	// census on every pass it is due, and deletes only when opted in.
	r.sweepContainerImageSupportsIfDue(ctx, policy)
	if generationRetentionLeaseLost(ctx) {
		return fmt.Errorf("generation retention pass: %w", errGenerationRetentionLeaseLost)
	}
	return nil
}

func (r *Runner) recordLeaseContended(ctx context.Context) {
	if r.Instruments != nil && r.Instruments.GenerationRetentionSkipped != nil {
		r.Instruments.GenerationRetentionSkipped.Add(
			ctx,
			1,
			metric.WithAttributes(attribute.String("reason", "lease_contended")),
		)
	}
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
