// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// Maintainer for the #3466 collector-readiness evidence summary read model. See
// the collector readiness evidence summary design.
//
// Reconcile modes (#12925). The atomic, idempotent full resweep
// (RebuildAllCollectorEvidence: upsert-all + delete-stale in one statement)
// recomputes every active scope from fact_records, so it cannot miss a change
// class (generation-activation flips, tombstones set via re-upsert, hard
// deletes, FK-cascade generation prunes). It runs on cold startup (whenever no
// full watermark exists yet) and every FullResweepInterval (default 30m) as the
// backstop. Between full resweeps each cycle runs the incremental refresh
// (RefreshChangedCollectorEvidence): it recomputes only active scopes with a
// missing summary row or generation, workflow work item, or fact work item
// activity since the last materialization minus a 2m lookback, and prunes
// every summary row whose scope generation is no longer active without
// reading fact_records. A change those signals cannot see (for example a fact
// written with no work-item or generation timestamp movement, or a writer
// transaction that commits more than the lookback after it stamped
// updated_at) waits for the next full resweep, so the worst-case lag is
// FullResweepInterval.
//
// Conflict domain: the whole collector_evidence_summary table during a
// reconcile. A single-owner partition lease (partitionCount = 1) keeps one
// reducer instance reconciling at a time. A resweep can run longer than the
// lease TTL, so a heartbeat renews the lease every TTL/3 while it runs and
// cancels the statement if the lease is lost or can no longer be renewed in
// time (runUnderLease). The cancel reaches PostgreSQL asynchronously, so a
// brief overlap remains possible; both reconciles are idempotent and converge
// to the same state. The reconcile stays off the hot fact-write path, so it
// adds no per-row write cost and no counter-row contention.
//
// Cadence vs freshness: the summary's MAX(observed_at)/MAX(ingested_at) feed the
// collector promotion stale verdict (status.evidenceIsStale). The default 60s
// cadence, and the 30m full backstop bounding what incremental cycles miss, are
// far smaller than collector.DefaultPromotionStaleAfter (24h), so the
// materialization lag can never flip a stale verdict.

const (
	// Domain names the maintainer's single-owner lease
	// partition. It is not a shared-projection edge domain; it only scopes the
	// lease so one instance resweeps at a time.
	Domain = "collector_evidence_summary"

	defaultCollectorEvidenceSummaryLeaseOwnerName = "collector-evidence-summary-maintainer"
	defaultCollectorEvidenceSummaryInterval       = 60 * time.Second
	defaultCollectorEvidenceSummaryLeaseTTL       = 120 * time.Second
	maxCollectorEvidenceSummaryBackoff            = 5 * time.Minute

	// Lease claim and release bounds (#12560, mirroring the
	// repo-dependency runner's #12508 fix): the claim and the release
	// each run on a context that survives shutdown cancellation,
	// bounded at 10s, so a stalled database can delay shutdown by up
	// to 20s (10s claim + 10s release). Since ReleasePartitionLease
	// begins its transaction on the release context, its COMMIT is
	// bounded by the same 10s.
	collectorEvidenceLeaseClaimTimeout   = 10 * time.Second
	collectorEvidenceLeaseReleaseTimeout = 10 * time.Second
)

// Rebuilder reconciles collector_evidence_summary to the
// current active fact set. Implemented by
// collector.CollectorEvidenceSummaryStore.RebuildAllCollectorEvidence.
type Rebuilder interface {
	RebuildAllCollectorEvidence(ctx context.Context, materializedAt any) error
}

// LeaseManager is the single-owner lease seam, satisfied
// by the existing shared-intent partition lease store.
type LeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

// FreshnessLookup reports the newest resweep watermark from
// collector_evidence_summary_materialization (falling back to
// MAX(materialized_at) over collector_evidence_summary before the first
// post-519 resweep), or ok=false when neither exists yet. After a post-519
// resweep completes, ok is true even when the active fleet is empty.
// Implemented by collector.CollectorEvidenceSummaryStore.LastCollectorEvidenceMaterializedAt.
//
// It is the durable last-materialized guard: because the lease is released after
// each resweep, every reducer replica could otherwise reclaim it and run the full
// O(active facts) scan on its own cadence. Checking this watermark under the lease
// lets a replica skip a resweep when the summary is already fresher than the
// cadence, so cluster-wide resweeps cap at ~one per cadence regardless of replica
// count while keeping fast crash failover (any replica may resweep when stale).
type FreshnessLookup interface {
	LastCollectorEvidenceMaterializedAt(ctx context.Context) (time.Time, bool, error)
}

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by this maintainer. Nil means ungated, so
// isolated tests need no gate (#12922).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// LoopCollectorEvidenceSummary is the maintenance-gate loop label for this
// maintainer. It matches Domain, the lease partition name.
const LoopCollectorEvidenceSummary = "collector_evidence_summary"

// Maintainer runs the periodic atomic resweep that keeps
// the collector-readiness evidence summary current.
type Maintainer struct {
	Rebuilder Rebuilder
	// Refresher runs the incremental dirty-scope refresh between full
	// resweeps. Nil, or a nil FullFreshness, makes every cycle a full
	// resweep.
	Refresher ChangedRefresher
	// FullFreshness reports the last full resweep; it decides when the
	// periodic full backstop is due.
	FullFreshness FullFreshnessLookup
	LeaseManager  LeaseManager
	// Freshness is the durable last-materialized guard. When set, a held lease
	// resweep is skipped if the summary is newer than MinResweepInterval, so
	// multiple replicas reclaiming the released lease do not each run the full
	// O(active facts) scan every cadence. Nil disables the guard (always resweep).
	Freshness FreshnessLookup
	// Gate optionally pauses heavy cycles (#12922). Nil means ungated.
	// The gate is acquired before the partition lease inside RunOnce, so
	// a paused pass never claims the lease.
	Gate MaintenanceGate
	// Wait replaces the inter-cycle sleep; nil uses a real timer.
	// Injected in tests, mirroring sibling gated runners.
	Wait func(context.Context, time.Duration) error
	// Now defaults to time.Now (UTC stamped at use). Injected in tests.
	Now func() time.Time
	// Interval is the resweep cadence; defaults to 60s.
	Interval time.Duration
	// MinResweepInterval is the freshness floor for the guard; a resweep is
	// skipped when the summary watermark is younger than this. Defaults to
	// Interval, so cluster-wide resweeps cap at ~one per cadence.
	MinResweepInterval time.Duration
	// LeaseOwner identifies this instance; defaults to a stable owner name.
	LeaseOwner string
	// LeaseTTL bounds a lost-owner takeover; defaults to 120s. A running
	// reconcile renews the lease every LeaseTTL/3.
	LeaseTTL time.Duration
	// FullResweepInterval is the full-reconcile backstop cadence; defaults
	// to 30m.
	FullResweepInterval time.Duration
	// IncrementalLookback widens the incremental since bound below the last
	// materialization; defaults to 2m.
	IncrementalLookback time.Duration
	Logger              *slog.Logger

	// newHeartbeatTicker replaces time.NewTicker for the lease heartbeat in
	// tests.
	newHeartbeatTicker func(time.Duration) (<-chan time.Time, func())
}

func (m Maintainer) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func (m Maintainer) interval() time.Duration {
	if m.Interval > 0 {
		return m.Interval
	}
	return defaultCollectorEvidenceSummaryInterval
}

func (m Maintainer) minResweepInterval() time.Duration {
	if m.MinResweepInterval > 0 {
		return m.MinResweepInterval
	}
	return m.interval()
}

func (m Maintainer) leaseOwner() string {
	if m.LeaseOwner != "" {
		return m.LeaseOwner
	}
	return defaultCollectorEvidenceSummaryLeaseOwnerName
}

func (m Maintainer) leaseTTL() time.Duration {
	if m.LeaseTTL > 0 {
		return m.LeaseTTL
	}
	return defaultCollectorEvidenceSummaryLeaseTTL
}

// claimLease claims the evidence lease on a shutdown-surviving context
// bounded by collectorEvidenceLeaseClaimTimeout.
func (m Maintainer) claimLease(ctx context.Context) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), collectorEvidenceLeaseClaimTimeout)
	defer cancel()
	return m.LeaseManager.ClaimPartitionLease(
		claimCtx, Domain, 0, 1, m.leaseOwner(), m.leaseTTL(),
	)
}

// releaseLease releases the evidence lease on a shutdown-surviving
// context bounded by collectorEvidenceLeaseReleaseTimeout. claimErr is
// the claim error that triggered the release, or nil at tick exit.
func (m Maintainer) releaseLease(ctx context.Context, claimErr error) error {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), collectorEvidenceLeaseReleaseTimeout)
	defer cancel()
	err := m.LeaseManager.ReleasePartitionLease(
		releaseCtx, Domain, 0, 1, m.leaseOwner(),
	)
	if err != nil && m.Logger != nil {
		attrs := []any{
			"domain", Domain,
			"partition_id", 0,
			"partition_count", 1,
			"lease_owner", m.leaseOwner(),
			"error", err,
		}
		if claimErr != nil {
			attrs = append(attrs,
				"release_trigger", "claim_error",
				"claim_error", claimErr.Error())
		} else {
			attrs = append(attrs, "release_trigger", "cycle_exit")
		}
		m.Logger.Warn("failed to release collector evidence summary lease; the lease may stay held until its TTL", attrs...)
	}
	return err
}

func (m Maintainer) validate() error {
	if m.Rebuilder == nil {
		return fmt.Errorf("collector evidence summary maintainer requires a rebuilder")
	}
	if m.LeaseManager == nil {
		return fmt.Errorf("collector evidence summary maintainer requires a lease manager")
	}
	return nil
}

// RunOnce claims the single-owner lease and, if acquired, runs one full or
// incremental reconcile under a lease heartbeat. It returns rebuilt=true only
// when this instance held the lease and the reconcile committed. The heartbeat
// stops before the lease is released, and the lease is always released before
// returning so a crashed/slow instance does not block takeover beyond the TTL.
func (m Maintainer) RunOnce(ctx context.Context) (rebuilt bool, err error) {
	if err := m.validate(); err != nil {
		return false, err
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return false, fmt.Errorf("claim collector evidence summary lease: %w", ctx.Err())
	}
	leaseSentAt := m.now()
	claimed, err := m.claimLease(ctx)
	if err != nil {
		// Release on every claim error: a claim can return granted=true
		// together with an error after committing (#12560).
		claimErr := fmt.Errorf("claim collector evidence summary lease: %w", err)
		_ = m.releaseLease(ctx, claimErr)
		return false, claimErr
	}
	if !claimed {
		return false, nil
	}
	defer func() {
		if relErr := m.releaseLease(ctx, nil); relErr != nil && err == nil {
			err = fmt.Errorf("release collector evidence summary lease: %w", relErr)
		}
	}()

	// Durable last-materialized guard: skip the reconcile when the summary is
	// already fresher than the cadence. This bounds cluster-wide reconciles to
	// ~one per cadence even though the lease is released between runs and
	// multiple replicas reclaim it on their own timers.
	var last time.Time
	var lastOK bool
	if m.Freshness != nil {
		var freshErr error
		last, lastOK, freshErr = m.Freshness.LastCollectorEvidenceMaterializedAt(ctx)
		if freshErr != nil {
			return false, fmt.Errorf("read collector evidence summary watermark: %w", freshErr)
		}
		if lastOK && m.now().Sub(last) < m.minResweepInterval() {
			return false, nil
		}
	}
	mode, since, err := m.chooseMode(ctx, last, lastOK)
	if err != nil {
		return false, err
	}

	start := time.Now()
	materializedAt := m.now()
	if err := m.runUnderLease(ctx, leaseSentAt, func(workCtx context.Context) error {
		return m.runMode(workCtx, mode, materializedAt, since)
	}); err != nil {
		return false, err
	}
	m.logCommitted(mode, since, time.Since(start))
	return true, nil
}

// runGatedOnce acquires the maintenance gate for one cycle and releases
// the slot when the cycle ends. A paused pass reports paused=true so Run
// waits the plain interval without mistaking the skip for lease
// contention or doubling the failure backoff; the gate is acquired
// before the partition lease inside RunOnce, so a paused pass never
// claims it (#12922).
func (m Maintainer) runGatedOnce(ctx context.Context) (rebuilt bool, paused bool, err error) {
	if m.Gate == nil {
		rebuilt, err := m.RunOnce(ctx)
		return rebuilt, false, err
	}
	release, reason, err := m.Gate.Acquire(ctx, LoopCollectorEvidenceSummary)
	if err != nil {
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		return false, true, nil
	}
	if reason != "" {
		return false, true, nil
	}
	defer release()
	rebuilt, err = m.RunOnce(ctx)
	return rebuilt, false, err
}

// logCommitted records a committed reconcile. Its duration is the operator's
// signal for reconcile cost against live fact volume; paired with the
// singleton watermarks it shows both cost and freshness. A full resweep logs
// at Info (at most once per FullResweepInterval per cluster); the per-cadence
// incremental refresh logs at Debug.
func (m Maintainer) logCommitted(mode resweepMode, since time.Time, elapsed time.Duration) {
	if m.Logger == nil {
		return
	}
	attrs := []any{
		"domain", Domain,
		"mode", string(mode),
		"duration_ms", elapsed.Milliseconds(),
	}
	if mode == resweepModeIncremental {
		attrs = append(attrs, "since", since)
		m.Logger.Debug("collector evidence summary resweep committed", attrs...)
		return
	}
	m.Logger.Info("collector evidence summary resweep committed", attrs...)
}

// Run resweeps once immediately (startup backfill/reconcile) and then on the
// configured cadence until ctx is cancelled. Errors are logged and retried with
// exponential backoff capped at maxCollectorEvidenceSummaryBackoff; the loop never
// exits on a transient resweep error so the read model keeps converging.
func (m Maintainer) Run(ctx context.Context) error {
	if err := m.validate(); err != nil {
		return err
	}
	backoff := m.interval()
	for {
		if ctx.Err() != nil {
			return nil
		}
		rebuilt, paused, err := m.runGatedOnce(ctx)
		if paused {
			if waitErr := m.wait(ctx, m.interval()); waitErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("wait for collector evidence summary gate pause: %w", waitErr)
			}
			continue
		}
		switch {
		case err != nil:
			if m.Logger != nil {
				m.Logger.Error("collector evidence summary resweep failed", "error", err)
			}
			backoff *= 2
			if backoff > maxCollectorEvidenceSummaryBackoff {
				backoff = maxCollectorEvidenceSummaryBackoff
			}
		default:
			// RunOnce logs the commit with its duration; nothing to add here.
			_ = rebuilt
			backoff = m.interval()
		}
		if err := m.wait(ctx, backoff); err != nil {
			return nil
		}
	}
}

// wait sleeps for d or returns early when ctx is cancelled. A configured
// Wait override replaces the timer in tests.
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
