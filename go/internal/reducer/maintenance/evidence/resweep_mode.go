// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"fmt"
	"time"
)

const (
	// defaultCollectorEvidenceFullResweepInterval is the full-reconcile
	// backstop cadence (#12925). It bounds how long a change the incremental
	// dirty-scope signals cannot see stays unreconciled; 30m is 48x smaller
	// than the 24h collector promotion stale window.
	defaultCollectorEvidenceFullResweepInterval = 30 * time.Minute

	// defaultCollectorEvidenceIncrementalLookback widens the incremental since
	// bound below the last materialization so a writer transaction that
	// stamped its timestamp before that watermark but committed after the
	// previous refresh's snapshot is still seen.
	defaultCollectorEvidenceIncrementalLookback = 2 * time.Minute
)

// resweepMode names the kind of reconcile one cycle runs.
type resweepMode string

const (
	resweepModeFull        resweepMode = "full"
	resweepModeIncremental resweepMode = "incremental"
)

// ChangedRefresher reconciles only the active scopes whose summary may have
// changed since a bound, plus every summary row whose scope generation is no
// longer active. Implemented by
// collector.CollectorEvidenceSummaryStore.RefreshChangedCollectorEvidence.
type ChangedRefresher interface {
	RefreshChangedCollectorEvidence(ctx context.Context, materializedAt any, since time.Time) error
}

// FullFreshnessLookup reports when the last full resweep committed, or
// ok=false when none has committed since the full watermark was introduced.
// Implemented by
// collector.CollectorEvidenceSummaryStore.LastFullCollectorEvidenceMaterializedAt.
type FullFreshnessLookup interface {
	LastFullCollectorEvidenceMaterializedAt(ctx context.Context) (time.Time, bool, error)
}

func (m Maintainer) fullResweepInterval() time.Duration {
	if m.FullResweepInterval > 0 {
		return m.FullResweepInterval
	}
	return defaultCollectorEvidenceFullResweepInterval
}

func (m Maintainer) incrementalLookback() time.Duration {
	if m.IncrementalLookback > 0 {
		return m.IncrementalLookback
	}
	return defaultCollectorEvidenceIncrementalLookback
}

// chooseMode picks a full or incremental cycle. last/lastOK are the
// materialized_at watermark already read for the freshness guard. Incremental
// needs a refresher, a full watermark lookup, a materialized_at watermark to
// bound since, and a full resweep younger than fullResweepInterval; anything
// else falls back to a full resweep, the pre-#12925 behavior.
func (m Maintainer) chooseMode(ctx context.Context, last time.Time, lastOK bool) (resweepMode, time.Time, error) {
	if m.Refresher == nil || m.FullFreshness == nil || !lastOK {
		return resweepModeFull, time.Time{}, nil
	}
	lastFull, ok, err := m.FullFreshness.LastFullCollectorEvidenceMaterializedAt(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read collector evidence summary full watermark: %w", err)
	}
	if !ok || m.now().Sub(lastFull) >= m.fullResweepInterval() {
		return resweepModeFull, time.Time{}, nil
	}
	return resweepModeIncremental, last.Add(-m.incrementalLookback()), nil
}

// runMode runs one reconcile of the chosen mode on ctx.
func (m Maintainer) runMode(ctx context.Context, mode resweepMode, materializedAt time.Time, since time.Time) error {
	if mode == resweepModeIncremental {
		if err := m.Refresher.RefreshChangedCollectorEvidence(ctx, materializedAt, since); err != nil {
			return fmt.Errorf("refresh changed collector evidence summary: %w", err)
		}
		return nil
	}
	if err := m.Rebuilder.RebuildAllCollectorEvidence(ctx, materializedAt); err != nil {
		return fmt.Errorf("resweep collector evidence summary: %w", err)
	}
	return nil
}
