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
// Correctness-first design choice (mirrors the #3389 winners maintainer): the
// maintainer reconciles collector_evidence_summary with the current active fact
// set by running the atomic, idempotent full resweep
// (RebuildAllCollectorEvidence: upsert-all + delete-stale in one statement) on
// startup and on a fixed cadence. This deliberately avoids per-scope dirty
// tracking because the atomic reconcile cannot miss a change class —
// generation-activation flips, tombstones (set via re-upsert, not a dedicated
// UPDATE), hard deletes, and FK-cascade generation prunes are all captured by
// recomputing from the current active set, removing the "missed dirty signal"
// correctness risk an incremental design would carry. Incremental per-scope
// recompute remains a future performance optimization.
//
// Conflict domain: the whole collector_evidence_summary table during a resweep. A
// single-owner partition lease (partitionCount = 1) keeps exactly one reducer
// instance resweeping at a time, so concurrent resweeps never contend on the
// table. The idempotent rebuild is the backstop if the lease is lost mid-run: the
// next owner's resweep reconciles to the same state. The resweep stays off the
// hot fact-write path, so it adds no per-row write cost and no counter-row
// contention against the live ingestion/reducer write load.
//
// Cadence vs freshness: the summary's MAX(observed_at)/MAX(ingested_at) feed the
// collector promotion stale verdict (status.evidenceIsStale). The default 60s
// cadence is ~1440x smaller than collector.DefaultPromotionStaleAfter
// (24h), so a one-cadence materialization lag can never flip a stale verdict.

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
// postgres.CollectorEvidenceSummaryStore.RebuildAllCollectorEvidence.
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
// Implemented by postgres.CollectorEvidenceSummaryStore.LastCollectorEvidenceMaterializedAt.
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

// Maintainer runs the periodic atomic resweep that keeps
// the collector-readiness evidence summary current.
type Maintainer struct {
	Rebuilder    Rebuilder
	LeaseManager LeaseManager
	// Freshness is the durable last-materialized guard. When set, a held lease
	// resweep is skipped if the summary is newer than MinResweepInterval, so
	// multiple replicas reclaiming the released lease do not each run the full
	// O(active facts) scan every cadence. Nil disables the guard (always resweep).
	Freshness FreshnessLookup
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
	// LeaseTTL bounds a lost-owner takeover; defaults to 120s.
	LeaseTTL time.Duration
	Logger   *slog.Logger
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

// RunOnce claims the single-owner lease and, if acquired, runs one atomic
// resweep. It returns rebuilt=true only when this instance held the lease and the
// resweep committed. The lease is always released before returning so a
// crashed/slow instance does not block takeover beyond the TTL.
func (m Maintainer) RunOnce(ctx context.Context) (rebuilt bool, err error) {
	if err := m.validate(); err != nil {
		return false, err
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return false, fmt.Errorf("claim collector evidence summary lease: %w", ctx.Err())
	}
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

	// Durable last-materialized guard: skip the expensive full resweep when the
	// summary is already fresher than the cadence. This bounds cluster-wide
	// resweeps to ~one per cadence even though the lease is released between runs
	// and multiple replicas reclaim it on their own timers.
	if m.Freshness != nil {
		last, ok, freshErr := m.Freshness.LastCollectorEvidenceMaterializedAt(ctx)
		if freshErr != nil {
			return false, fmt.Errorf("read collector evidence summary watermark: %w", freshErr)
		}
		if ok && m.now().Sub(last) < m.minResweepInterval() {
			return false, nil
		}
	}

	start := time.Now()
	if rbErr := m.Rebuilder.RebuildAllCollectorEvidence(ctx, m.now()); rbErr != nil {
		return false, fmt.Errorf("resweep collector evidence summary: %w", rbErr)
	}
	// Resweep duration is the operator's 3 AM signal for how long the full
	// reconcile takes against live fact volume; paired with the singleton
	// materialized_at watermark it shows both cost and freshness.
	if m.Logger != nil {
		m.Logger.Debug(
			"collector evidence summary resweep committed",
			"domain", Domain,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	}
	return true, nil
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
		rebuilt, err := m.RunOnce(ctx)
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

// wait sleeps for d or returns early when ctx is cancelled.
func (m Maintainer) wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
