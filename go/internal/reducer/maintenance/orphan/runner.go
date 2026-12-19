// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orphan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// defaultGraphOrphanSweepLeaseTTL is 10 minutes so one sweep cycle's lease
// outlasts the graph write budget with margin: QA's
// ESHU_CANONICAL_WRITE_TIMEOUT is 300s, and a 5m lease reached the end of the
// lease with no margin when a write ran to its full budget, admitting a
// second holder mid-cycle (#7047). 10m keeps crash failover delay small
// against the hourly poll. If a cycle ever outgrows a fixed TTL, the renewal
// heartbeat precedent is ProcessPartitionOnce's TTL/2 same-owner re-claim
// (#4449), not a longer TTL.
const (
	defaultGraphOrphanSweepPollInterval = time.Hour
	defaultGraphOrphanSweepLeaseTTL     = 10 * time.Minute
)

// PartitionLeaseManager manages partition leases for the graph orphan sweep.
// It mirrors sharedintent.PartitionLeaseManager (shared_projection_worker.go)
// method-for-method. It is declared locally rather than imported from the
// reducer root: the root's own PartitionLeaseManager is genuine root-owned
// logic shared by several families that have not moved out of root yet, so
// importing it would violate the rule that a family subpackage never imports
// the reducer root (issue #6061). Go interfaces are satisfied structurally,
// so the same concrete lease-store implementation root wires into other
// families' readers also satisfies this local declaration without any code
// duplication.
type PartitionLeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

const (
	graphOrphanSweepLeaseDomain         = "graph_orphan_sweep"
	graphOrphanSweepLeasePartitionID    = 0
	graphOrphanSweepLeasePartitionCount = 1
)

// Lease claim and release bounds (#12560, mirroring the repo-dependency
// runner's #12508 fix): the claim and the release each run on a context
// that survives the cycle's own cancellation, bounded at 10s, so a claim
// Postgres commits after shutdown cancels the client is learned about and
// released instead of stranding the sweep lease for its full TTL. A
// stalled database can delay shutdown by up to 20s (10s claim + 10s
// release). Since ReleasePartitionLease begins its transaction on the
// release context, its COMMIT is bounded by the same 10s.
const (
	graphOrphanSweepLeaseClaimTimeout   = 10 * time.Second
	graphOrphanSweepLeaseReleaseTimeout = 10 * time.Second
)

// ErrSweeperRequired reports missing graph orphan sweep wiring.
var ErrSweeperRequired = errors.New("graph orphan sweeper is required")

// Policy bounds zero-relationship graph node cleanup.
type Policy struct {
	OrphanTTL  time.Duration
	BatchLimit int
	CountLimit int
	Labels     []string
}

// Result summarizes one bounded graph orphan cleanup cycle.
type Result struct {
	LeaseAcquired bool
	Counts        map[string]int64
	Marked        map[string]int64
	Deleted       map[string]int64
	// Skipped counts write statements that were not executed because
	// a preceding cheap count query returned zero.
	Skipped map[string]int64
	// InvalidatedFingerprints counts the deployable_unit_correlation
	// reopen fingerprint rows the cycle deleted after the graph commit:
	// swept repositories (push, #8316). Gap reconciliation lives in the
	// maintenance pass, never in the sweep, so the sweep deletes no gap
	// rows here.
	InvalidatedFingerprints int64
	// DeployableUnitGapRepos is retained for the result shape and stays 0
	// from the sweep: gap reconciliation lives in the maintenance pass
	// (#8316, #8371).
	DeployableUnitGapRepos int
	Duration               time.Duration
}

// Sweeper runs one bounded orphan-node cleanup cycle.
type Sweeper interface {
	SweepOrphanNodes(context.Context, Policy) (Result, error)
}

// Config configures the graph orphan cleanup loop.
type Config struct {
	PollInterval time.Duration
	LeaseOwner   string
	LeaseTTL     time.Duration
	Policy       Policy
}

func (c Config) pollInterval() time.Duration {
	if c.PollInterval <= 0 {
		return defaultGraphOrphanSweepPollInterval
	}
	return c.PollInterval
}

func (c Config) leaseOwner() string {
	return c.LeaseOwner
}

func (c Config) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultGraphOrphanSweepLeaseTTL
	}
	return c.LeaseTTL
}

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by this runner. Nil means ungated, so
// isolated tests need no gate (#12922).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// LoopGraphOrphanSweep is the maintenance-gate loop label.
const LoopGraphOrphanSweep = "graph_orphan_sweep"

// Runner sweeps aged zero-relationship graph nodes beside the
// reducer's normal intent processing.
type Runner struct {
	Sweeper      Sweeper
	LeaseManager PartitionLeaseManager
	Config       Config
	Wait         func(context.Context, time.Duration) error
	// Gate optionally pauses heavy cycles (#12922). Nil means ungated.
	// The gate is acquired before the sweep lease so a paused pass never
	// claims the partition.
	Gate MaintenanceGate

	Logger *slog.Logger
}

// claimLease claims the sweep lease on a shutdown-surviving context
// bounded by graphOrphanSweepLeaseClaimTimeout.
func (r *Runner) claimLease(ctx context.Context) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), graphOrphanSweepLeaseClaimTimeout)
	defer cancel()
	return r.LeaseManager.ClaimPartitionLease(
		claimCtx,
		graphOrphanSweepLeaseDomain,
		graphOrphanSweepLeasePartitionID,
		graphOrphanSweepLeasePartitionCount,
		r.Config.leaseOwner(),
		r.Config.leaseTTL(),
	)
}

// releaseLease releases the sweep lease on a shutdown-surviving context
// bounded by graphOrphanSweepLeaseReleaseTimeout. claimErr is the claim
// error that triggered the release, or nil at cycle exit.
func (r *Runner) releaseLease(ctx context.Context, claimErr error) {
	releaseCtx, releaseCancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		graphOrphanSweepLeaseReleaseTimeout,
	)
	defer releaseCancel()
	err := r.LeaseManager.ReleasePartitionLease(
		releaseCtx,
		graphOrphanSweepLeaseDomain,
		graphOrphanSweepLeasePartitionID,
		graphOrphanSweepLeasePartitionCount,
		r.Config.leaseOwner(),
	)
	if err == nil || r.Logger == nil {
		return
	}
	attrs := []any{
		slog.String("domain", graphOrphanSweepLeaseDomain),
		slog.Int("partition_id", graphOrphanSweepLeasePartitionID),
		slog.Int("partition_count", graphOrphanSweepLeasePartitionCount),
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
	r.Logger.WarnContext(
		releaseCtx,
		"graph orphan sweep partition lease release failed; the lease may stay held until its TTL",
		attrs...,
	)
}

// Run drains eligible orphan sweep batches until the context is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		result, err := r.runGatedOnce(ctx)
		if err != nil {
			r.recordFailure(ctx, err)
			if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
				if graphOrphanSweepContextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for graph orphan sweep retry: %w", waitErr)
			}
			continue
		}
		if graphOrphanSweepTotal(result.Deleted) > 0 {
			continue
		}
		if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
			if graphOrphanSweepContextDone(ctx, waitErr) {
				return nil
			}
			return fmt.Errorf("wait for graph orphan sweep work: %w", waitErr)
		}
	}
}

// runGatedOnce acquires the maintenance gate for one cycle and releases
// the slot when the cycle ends; a paused pass is a clean skip (#12922).
func (r *Runner) runGatedOnce(ctx context.Context) (Result, error) {
	if r.Gate == nil {
		return r.RunOnce(ctx)
	}
	release, reason, err := r.Gate.Acquire(ctx, LoopGraphOrphanSweep)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, nil
	}
	if reason != "" {
		return Result{}, nil
	}
	defer release()
	return r.RunOnce(ctx)
}

// RunOnce executes one bounded graph orphan cleanup cycle.
func (r *Runner) RunOnce(ctx context.Context) (Result, error) {
	if err := r.validate(); err != nil {
		return Result{}, err
	}
	if r.LeaseManager != nil {
		// The claim ignores cancellation, so do not start one at shutdown.
		if ctx.Err() != nil {
			return Result{}, fmt.Errorf("claim graph orphan sweep lease: %w", ctx.Err())
		}
		claimed, err := r.claimLease(ctx)
		if err != nil {
			// Release on every claim error: a claim can return
			// granted=true together with an error after committing
			// (#12560).
			claimErr := fmt.Errorf("claim graph orphan sweep lease: %w", err)
			r.releaseLease(ctx, claimErr)
			return Result{}, claimErr
		}
		if !claimed {
			return Result{LeaseAcquired: false}, nil
		}
		defer func() { r.releaseLease(ctx, nil) }()
	}
	result, err := r.Sweeper.SweepOrphanNodes(ctx, r.Config.Policy)
	if err != nil {
		return Result{}, fmt.Errorf("sweep graph orphan nodes: %w", err)
	}
	result.LeaseAcquired = true
	r.recordResult(ctx, result)
	return result, nil
}

func (r *Runner) validate() error {
	if r.Sweeper == nil {
		return ErrSweeperRequired
	}
	if r.LeaseManager != nil && r.Config.leaseOwner() == "" {
		return fmt.Errorf("graph orphan sweep lease owner is required")
	}
	return nil
}

func (r *Runner) wait(ctx context.Context, d time.Duration) error {
	if r.Wait != nil {
		return r.Wait(ctx, d)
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

func (r *Runner) recordResult(ctx context.Context, result Result) {
	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"graph orphan sweep cycle completed",
		slog.Bool("lease_acquired", result.LeaseAcquired),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
		slog.Int64("orphan_count_total", graphOrphanSweepTotal(result.Counts)),
		slog.Int64("marked_total", graphOrphanSweepTotal(result.Marked)),
		slog.Int64("deleted_total", graphOrphanSweepTotal(result.Deleted)),
		slog.Any("counts_by_label", result.Counts),
		slog.Any("marked_by_label", result.Marked),
		slog.Any("deleted_by_label", result.Deleted),
		slog.Int64("writes_skipped_total", graphOrphanSweepTotal(result.Skipped)),
		slog.Any("skipped_by_label", result.Skipped),
		slog.Int64("deployable_unit_fingerprints_invalidated", result.InvalidatedFingerprints),
		slog.Int("deployable_unit_gap_repos", result.DeployableUnitGapRepos),
		slog.Float64("duration_seconds", result.Duration.Seconds()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

func (r *Runner) recordFailure(ctx context.Context, err error) {
	if r.Logger != nil {
		r.Logger.ErrorContext(
			ctx,
			"graph orphan sweep cycle failed",
			log.Err(err),
			slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
			telemetry.FailureClassAttr("graph_orphan_sweep_error"),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

func graphOrphanSweepTotal(values map[string]int64) int64 {
	var total int64
	for _, count := range values {
		total += count
	}
	return total
}

func graphOrphanSweepContextDone(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		ctx.Err() != nil
}
