// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// pinWinnersResweepStatementTimeoutSQL pins the Dec 7 statement guard for
// the tick transaction: every statement past the timeout aborts with
// SQLSTATE 57014, which the tick classifies as statement_timeout.
const pinWinnersResweepStatementTimeoutSQL = `SELECT set_config('statement_timeout', $1, true)`

// resweepStatementTimeout resolves the Dec 7 statement guard: the configured
// ResweepStatementTimeout, or the default sized from the post-fix tick
// maximum.
func (s SupplyChainImpactWinnersStore) resweepStatementTimeout() time.Duration {
	if s.ResweepStatementTimeout <= 0 {
		return defaultWinnersResweepStatementTimeout
	}
	return s.ResweepStatementTimeout
}

// pinResweepStatementTimeout pins the Dec 7 statement guard on the tick
// transaction.
func (s SupplyChainImpactWinnersStore) pinResweepStatementTimeout(ctx context.Context, tx db.Transaction) error {
	timeout := s.resweepStatementTimeout()
	if _, err := tx.ExecContext(ctx, pinWinnersResweepStatementTimeoutSQL, formatWinnersResweepTimeout(timeout)); err != nil {
		return fmt.Errorf("pin supply chain impact winners resweep statement timeout: %w", err)
	}
	return nil
}

// formatWinnersResweepTimeout renders a timeout for Postgres set_config,
// following the winners wake lock_timeout precedent. A positive timeout
// below one millisecond clamps up to 1 ms: Postgres reads "0ms" as no
// timeout, which would silently disable a guard the operator set.
func formatWinnersResweepTimeout(timeout time.Duration) string {
	if timeout > 0 && timeout < time.Millisecond {
		timeout = time.Millisecond
	}
	return fmt.Sprintf("%dms", timeout.Milliseconds())
}

// winnersResweepTimeoutClass returns the distinct failure class for a
// server-side statement-timeout abort (SQLSTATE 57014: the Dec 7 guard
// tripping), or "" when err is nil or another failure. It complements
// winnersWriteConflictClass (deadlock/serialization_failure): the tick
// records whichever classifies, so the guard trips observably instead of
// hiding inside unclassified errors.
func winnersResweepTimeoutClass(err error) string {
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) {
		return ""
	}
	if pgErr.Code == "57014" {
		return "statement_timeout"
	}
	return ""
}

// wakeWinnersWaits reopens the advisory waits the tick's committed watermark
// covers, in the tick's transaction. It pins the save's lock wait first
// (#7597: lock_timeout 2s) and maps lock_timeout/deadlock aborts to the
// retryable class-less contention error, so a contended tick rolls back and
// re-ticks on the maintainer's cadence instead of wedging behind a parked
// consumer's Fail. A zero watermark means no stamp committed and wakes
// nothing.
func (s SupplyChainImpactWinnersStore) wakeWinnersWaits(
	ctx context.Context,
	tx db.Transaction,
	watermark time.Time,
) error {
	if watermark.IsZero() {
		return nil
	}
	if _, err := tx.ExecContext(ctx, pgshared.WinnersWakeLockTimeoutSQL,
		fmt.Sprintf("%dms", pgshared.DefaultWinnersWakeLockTimeout.Milliseconds())); err != nil {
		return pgshared.ClassifyWinnersWakeError(fmt.Errorf("pin winners wake lock timeout: %w", err))
	}
	if _, err := reducerqueue.WakeWinnersWatermark(ctx, tx, s.Instruments, reducerqueue.WaitingWakeSiteInTx,
		watermark.UTC(), time.Now().UTC()); err != nil {
		return pgshared.ClassifyWinnersWakeError(err)
	}
	return nil
}

// runKeyedOrFull expands the admitted window to identifiers, applies the cap,
// and runs the bounded keyed apply. It reports the sweep-start reason
// (keyed_cap or scanned_volume), and writes nothing, when the window is
// over the cap or its first identifier escapes on scanned volume: the
// caller then starts the bounded full sweep (#11119 rule B, #11442).
// tickStamp is the DB-clock stamp the tick read before
// admission (#10706): every branch that stamps S stamps this same S, never a
// later re-read.
func (s SupplyChainImpactWinnersStore) runKeyedOrFull(
	ctx context.Context,
	tx db.Transaction,
	bounds winnersChunkBounds,
	tickStamp time.Time,
	result *contractsupply.SupplyChainImpactWinnersResweep,
) (escapeReason string, err error) {
	// The identifier set is built, and the cap checked, in this order on purpose:
	// the cap counts distinct identifiers, which exist only after the scope rows
	// are expanded. The expansion covers only the admitted dirty-row window,
	// and within it only the oldest scope pairs that fit the supports-row
	// budget (#11836): a backlog of scope rows (bootstrap seeding, a reducer
	// outage, a sweep's residual) drains over successive ticks instead of
	// reading every finding of those generations at once. The cap is checked
	// on what was expanded (ruling B4).
	var over bool
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseBuildIdents, func() error {
		expansion, err := buildWinnersKeyedIdentsPhase(ctx, tx, bounds.ScopeRows)
		if err != nil {
			return err
		}
		result.ScopePairsExpanded = expansion.pairsExpanded
		result.ScopePairsDeferred = expansion.pairsDeferred
		result.ScopeRowsExpanded = expansion.rowsExpanded
		s.Instruments.RecordSupplyChainImpactWinnersScopeExpansion(ctx,
			expansion.pairsExpanded-expansion.pairsEmpty, expansion.pairsEmpty, expansion.pairsDeferred, expansion.rowsExpanded)
		idents, err := scanWinnersInt64(ctx, tx, countWinnersKeyedIdentsSQL, "count keyed identifiers")
		if err != nil {
			return err
		}
		over, err = s.overKeyedCap(ctx, tx, idents)
		return err
	}); err != nil {
		return "", err
	}
	if over {
		// #11119 rule B: the caller starts the bounded full sweep; nothing
		// admitted is deleted and nothing is rebuilt in the tick.
		return telemetry.SupplyChainImpactWinnersFullReasonKeyedCap, nil
	}
	chunk, err := s.runKeyedActiveFactsPhase(ctx, tx, bounds, result)
	if err != nil {
		return "", err
	}
	if chunk.scannedVolumeEscape {
		// #11442: nothing was admitted or deleted; the caller starts the
		// bounded full sweep with reason scanned_volume.
		s.noteScannedVolumeEscape(ctx, chunk, bounds)
		return telemetry.SupplyChainImpactWinnersFullReasonScannedVolume, nil
	}
	return "", s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseApply, func() error {
		tally, remaining, remainingMin, upperBound, skips, err := settleWinnersKeyedDirtyLog(ctx, tx, false, &result.ScopeRemainderConverted)
		if err != nil {
			return err
		}
		result.SettleSkippedNotInChunk = skips.NotInChunk
		result.SettleSkippedVersionMismatch = skips.VersionMismatch
		// The #9975 drain discriminator, recorded where the tick computes
		// it, like the scope-remainder count above: admitted rows the
		// applied drain left queued, by reason. The maintainer's
		// recordKeyedSignals stays untouched, so the signal counts once.
		s.Instruments.RecordSupplyChainImpactWinnersSettleSkipped(ctx, telemetry.SupplyChainImpactWinnersSettleSkipNotInChunk, result.SettleSkippedNotInChunk)
		s.Instruments.RecordSupplyChainImpactWinnersSettleSkipped(ctx, telemetry.SupplyChainImpactWinnersSettleSkipVersionMismatch, result.SettleSkippedVersionMismatch)
		s.Instruments.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, result.ScopeRemainderConverted)
		result.Identifiers = tally.total()
		result.TriggerCaptured = tally.triggerSources()
		result.Remaining, result.RemainingUpperBound = remaining, upperBound
		// Every pass stamps: S when the log drained, else the horizon H over
		// the rows it leaves queued. Bounded stays the capacity signal the
		// maintainer re-ticks on; it no longer gates the stamp. Either
		// admission bound stops the tick the same way. S is the
		// stamp the tick read before admission, never a post-settle re-read.
		// A deferred scope pair (#11836) is still queued, so remaining > 0
		// already holds; it is named too so the signal never depends on it.
		result.Bounded = chunk.Truncated || chunk.budgetTruncated || remaining > 0 || result.ScopePairsDeferred > 0
		var candidate time.Time
		if remaining > 0 {
			if candidate, err = horizonCandidate(remainingMin); err != nil {
				return err
			}
		} else {
			candidate = tickStamp
		}
		applySQL := applyWinnersKeyedSQL
		if chunk.KeyPresenceProbe {
			applySQL = applyWinnersKeyedTop1SQL
		}
		if err := applyWinnersKeyedWithSQL(ctx, tx, candidate, result, applySQL); err != nil {
			return err
		}
		// #11466: claim the enrichment first-carry stamps for the
		// recomputed identifier set in this same transaction, stamped
		// with the tick candidate so a newly carried value shares its
		// row version's materialized_at. Keys outside the set did not
		// change on this tick; only a full resweep backfills their
		// missing stamps. A claim failure fails the tick.
		if err := claimSupplyChainImpactWinnersEnrichmentFirstCarry(ctx, tx, true, candidate); err != nil {
			return err
		}
		watermark, err := scanWinnersTime(ctx, tx, selectWinnersWatermarkSQL, "read committed supply chain impact winners watermark")
		if err != nil {
			return err
		}
		result.Watermark = watermark
		return nil
	})
}

// runKeyedActiveFactsPhase executes the build_active_facts phase (chunk probe
// plus TOP-1 or fallback active-facts build) and populates chunk metrics on
// result. Shared verbatim by K=1 and K=16 keyed ticks (#11940).
func (s SupplyChainImpactWinnersStore) runKeyedActiveFactsPhase(
	ctx context.Context,
	tx db.Transaction,
	bounds winnersChunkBounds,
	result *contractsupply.SupplyChainImpactWinnersResweep,
) (winnersChunkOutcome, error) {
	var chunk winnersChunkOutcome
	var kept, scanned int64
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseBuildActiveFacts, func() error {
		var err error
		if chunk, err = buildWinnersKeyedChunk(ctx, tx, bounds); err != nil {
			return err
		}
		if chunk.scannedVolumeEscape {
			// #11442: no identifier was probed, so there is no narrow
			// table to build active facts from; the counted hot copies
			// ride the result as the scanned count.
			scanned = chunk.hotCopies
			return nil
		}
		if chunk.KeyPresenceProbe {
			kept, scanned, err = s.buildWinnersKeyedTop1ActiveFacts(ctx, tx)
			return err
		}
		if _, err := tx.ExecContext(ctx, analyzeWinnersKeyedNarrowSQL); err != nil {
			return fmt.Errorf("analyze supply chain impact winners keyed narrow probe: %w", err)
		}
		if _, err := tx.ExecContext(ctx, buildWinnersKeyedActiveFactsNarrowSQL); err != nil {
			return fmt.Errorf("build supply chain impact winners keyed active facts: %w", err)
		}
		if kept, err = countWinnersKeyedKeptFacts(ctx, tx); err != nil {
			return err
		}
		if scanned, err = countWinnersKeyedScannedCopies(ctx, tx); err != nil {
			return err
		}
		for _, stmt := range []string{addWinnersKeyedOperatorFactsNarrowSQL, analyzeWinnersKeyedActiveFactsSQL} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("build supply chain impact winners keyed active facts: %w", err)
			}
		}
		return nil
	}); err != nil {
		return winnersChunkOutcome{}, err
	}
	result.ChunkIdentifiers = chunk.Identifiers
	result.ChunkKeptRows = kept
	result.ChunkScannedCopies = scanned
	result.ChunkTruncatedBy = winnersChunkTruncatedBy(chunk)
	if chunk.KeyPresenceProbe {
		result.ProbeVariant = contractsupply.WinnersProbeVariantTop1
	} else {
		result.ProbeVariant = contractsupply.WinnersProbeVariantFallback
	}
	return chunk, nil
}

// noteScannedVolumeEscape records one #11442 escape: the counter, a log
// line, and span attributes. Only counts ride these signals — the hot
// identifier itself never becomes a metric label.
func (s SupplyChainImpactWinnersStore) noteScannedVolumeEscape(
	ctx context.Context,
	chunk winnersChunkOutcome,
	bounds winnersChunkBounds,
) {
	threshold := resolveWinnersScannedVolumeEscapeThreshold(bounds, chunk.KeyPresenceProbe)
	s.Instruments.RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx)
	s.logger().InfoContext(ctx, "supply chain impact winners scanned-volume escape: first identifier past threshold, handing off to bounded full sweep",
		slog.Int64("hot_copies", chunk.hotCopies),
		slog.Int64("escape_threshold", threshold),
		slog.String("reason", telemetry.SupplyChainImpactWinnersFullReasonScannedVolume))
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(
			attribute.Int64("hot_copies", chunk.hotCopies),
			attribute.Int64("escape_threshold", threshold),
			attribute.String("escape_reason", telemetry.SupplyChainImpactWinnersFullReasonScannedVolume),
		)
	}
}
