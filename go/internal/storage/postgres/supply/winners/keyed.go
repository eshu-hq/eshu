// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Defaults of the keyed cap (#9805). They are the ruling's starting values,
// not tuned numbers: a keyed tick that would recompute more than 50,000
// identifiers, or more than half the stored winners, is no cheaper than a
// full and starts the bounded full sweep instead (#11119).
const (
	defaultWinnersKeyedMaxIdentifiers = 50000
	defaultWinnersKeyedMaxKeyFraction = 0.5
)

// defaultWinnersResweepStatementTimeout bounds every statement of a keyed
// tick transaction (Dec 7 guard): 120 s. Sized from the post-fix tick
// maximum: the largest healthy single statement is the active-facts build
// over a budgeted ~10k-copy narrow table (about 10-20 s at cold I/O per the
// Dec 5(a) unit cost), so the guard sits about 6x above it and still below
// the incident class (the 132 s narrow probe, the 264 s holder). It is a
// guard, never the fix: tripping rolls the tick back with the distinct
// statement_timeout failure class and the maintainer re-ticks on cadence.
// It covers every statement of the tick: past the keyed cap the tick starts
// the bounded full sweep instead of a rebuild (#11119), so no statement of
// the tick needs the guard lifted. Zero or negative
// ResweepStatementTimeout means this default. The coordinator confirms and
// tunes the value against the measured post-fix QA tick maximum.
const defaultWinnersResweepStatementTimeout = 120 * time.Second

// ResweepWinnersKeyed consumes the dirty log and recomputes only the canonical
// keys it names, in one transaction under the same single-flight lock as the
// full resweep. It writes a row version only for a winner that is new or
// changed and deletes stored winners of the keys that are no longer produced.
//
// The transaction is chunk-bounded (#9805 chunked consume, Dec 6(ii)): it
// admits the oldest ChunkMaxDirtyRows dirty rows as candidates, expands their
// scope pairs oldest first up to ChunkMaxScopeRows supports rows and leaves
// the rest queued (#11836), probes the
// oldest-first budgeted prefix of the post-expansion identifiers through the
// 291 five-tuple probe (at most ChunkMaxIdentifiers identifiers and at most
// ChunkMaxScannedCopies pre-filter scanned copies), then deletes exactly the
// dirty rows it applied — claim and consume stay atomic per chunk, and a
// rollback changes nothing. Every pass stamps
// the watermark (#10706 horizon): the tick stamp S when the log drained, or
// H = min(captured_at) of the remainder minus 1us when rows are still
// queued. The keyed and idle stamps resolve GREATEST(previous, candidate)
// so the watermark never regresses. S is the DB clock read once before admission, in the same
// domain as captured_at. A row that both executes and commits after the
// tick clock was read is never covered by the stamp; a row that executed
// before it but commits after the tick's snapshot stays covered for exactly
// one tick and the next tick applies it (see the late-commit tests). The
// result reports the re-read committed watermark on every path. A bounded
// pass reports Bounded with the remaining depth. Passes run
// one per maintainer tick (re-ticked immediately while Bounded), so a
// backlog drains as short spaced ticks, never as one long transaction. When
// the admitted window's identifiers exceed MaxIdentifiers, or MaxKeyFraction
// of the stored winners, the tick deletes no admitted row and runs no
// rebuild: it starts the bounded full sweep in the same transaction (reason
// keyed_cap, S_start the tick stamp), commits, and continues the sweep, which
// reports Path "full" when its final stamp commits (#11119 round-3 ruling
// decision 2). The same start happens with reason scanned_volume when the
// first identifier alone passes twice the scanned-copies budget (#11442).
// While a sweep of this binary's contract runs, the tick only continues it.
//
// When another resweep is in flight it consumes nothing and returns Skipped.
func (s SupplyChainImpactWinnersStore) ResweepWinnersKeyed(
	ctx context.Context,
) (contractsupply.SupplyChainImpactWinnersResweep, error) {
	var none contractsupply.SupplyChainImpactWinnersResweep
	if s.DB == nil {
		return none, fmt.Errorf("supply chain impact winners database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return none, fmt.Errorf("supply chain impact winners database must support transactions")
	}
	// claim covers the begin and the try-lock, the two round trips before the
	// tick owns the lock. The rollback is registered as soon as a transaction
	// exists, on the claim's failure path too.
	var tx db.Transaction
	var claimed bool
	err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseClaim, func() error {
		var err error
		if tx, err = beginner.Begin(ctx); err != nil {
			tx = nil
			return fmt.Errorf("begin supply chain impact winners keyed resweep: %w", err)
		}
		// The Dec 7 statement guard pins the whole tick transaction: any
		// keyed statement past the post-fix maximum aborts with the
		// distinct statement_timeout failure class instead of holding the
		// single-flight lock. It is the transaction's first statement so
		// no keyed statement runs unguarded.
		if err := s.pinResweepStatementTimeout(ctx, tx); err != nil {
			return err
		}
		claimed, err = claimSupplyChainImpactWinnersResweep(ctx, tx)
		return err
	})
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
	}
	if err != nil {
		return none, err
	}
	if !claimed {
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true}, nil
	}
	// #11117: the maintainer decided this tick from a contract read taken
	// before the lease claim. A newer binary's full can commit in between,
	// so the stored version is re-read under the lock: above this binary's,
	// the tick consumes, applies and stamps nothing, which also keeps the
	// over-cap sweep start below from starting a sweep of this binary's
	// statements over a table stamped with the newer contract.
	stored, err := readWinnersContract(ctx, tx)
	if err != nil {
		return none, err
	}
	if stored.HasVersion && stored.StoredVersion > stored.BinaryVersion {
		return contractsupply.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, nil
	}
	// #11119 rule A: a running bounded full sweep owns the table; the tick
	// continues it (or stands down under a newer target) and writes nothing
	// of its own.
	if swept, handled, err := s.keyedTickSweepExclusion(ctx, tx); err != nil || handled {
		return swept, err
	}
	bounds := s.chunkBounds()
	// The staging collapse runs under the resweep lock before the tick-clock
	// read (#10837 direction C): it folds at most one collapse budget of
	// staged marks into the versioned log with their version math before
	// admission snapshots the window (#11129). The union below covers the
	// rows the bounded collapse left behind: post-bound rows, below-lo late
	// commits, and rows that arrived mid-tick. A rollback restores the
	// staging deletes with the tick.
	var collapsed winnersStagingCollapseOutcome
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCollapse, func() error {
		var err error
		collapsed, err = collapseWinnersStaging(ctx, tx, int64(s.StagingCollapseMaxRows))
		return err
	}); err != nil {
		return none, err
	}
	s.Instruments.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, collapsed.Rows)
	// The tick stamp is read once, before admission (#10706): a row that
	// both executes and commits after this read carries a later captured_at,
	// so stamping S never covers it. captured_at is taken at INSERT, not at
	// commit, so a row that executed before this read and commits after the
	// residual read is covered by S for one tick while still queued; the next
	// tick applies it (the one-tick over-claim the late-commit tests pin).
	// Every branch below stamps this same S when its residual set is empty.
	var tickStamp time.Time
	var admitted int64
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseConsume, func() error {
		var err error
		if tickStamp, err = scanWinnersTime(ctx, tx, selectWinnersKeyedTickClockSQL, "read supply chain impact winners tick clock"); err != nil {
			return err
		}
		admitted, err = admitWinnersDirtyWindow(ctx, tx, bounds.DirtyRows)
		return err
	}); err != nil {
		return none, err
	}
	result := contractsupply.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed,
	}
	switch admitted {
	case 0:
		if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseStamp, func() error {
			// The window was empty at admission; rows that landed while the
			// tick ran are still counted now, so an idle tick never stamps
			// over them: with an empty log it stamps the pre-admission S,
			// else the horizon H over the rows that arrived mid-tick. The
			// residual unions the staging queue (#10837 direction C): the
			// collapse is bounded to one budget per tick, so the staged
			// rows left are its post-bound and below-lo leftovers plus
			// the mid-tick arrivals, and the horizon must cover them all.
			return stampWinnersIdleHorizon(ctx, tx, tickStamp, &result)
		}); err != nil {
			return none, err
		}
	default:
		reason, err := s.runKeyedOrFull(ctx, tx, bounds, tickStamp, &result)
		if err != nil {
			return none, err
		}
		switch {
		case reason != "" && collapsed.truncated():
			// #11836 ruling C: a sweep starts only in a transaction whose own
			// collapse folded every staged mark it saw, so this tick commits
			// the collapse with the idle horizon stamp and reports Bounded.
			if err := s.prefoldKeyedCapSweep(ctx, tx, tickStamp, collapsed, &result); err != nil {
				return none, err
			}
		case reason != "":
			// #11119 rule B / #11442: past the cap (or past the
			// scanned-volume threshold) the tick deletes no admitted row
			// and runs no rebuild; it starts the bounded full sweep in
			// this transaction, commits, and continues it in the driver.
			return s.startKeyedCapSweepReason(ctx, tx, tickStamp, reason)
		}
	}
	// #10876, #11250: the tick's watermark-advance save is the providing save
	// for winners_watermark waits. The in-tx wake runs after every stamp site
	// (idle S, keyed S-or-horizon) and before commit, carrying the re-read
	// committed watermark; the detached post-commit re-wake below closes the
	// park-vs-commit window for waiters that parked while this tx was open.
	// The waiting set is narrow (advisory only), and a tick that lost the
	// claim consumed and stamped nothing and returns above, so there is never
	// a wake without its stamp.
	wakeCtx, deferredRequeues := pgshared.DeferWakeRequeues(ctx) // #11624: count at commit.
	if err := s.wakeWinnersWaits(wakeCtx, tx, result.Watermark); err != nil {
		return none, err
	}
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCommit, tx.Commit); err != nil {
		return none, fmt.Errorf("commit supply chain impact winners keyed resweep: %w", err)
	}
	deferredRequeues.Flush(ctx, s.Instruments)
	s.wakeWinnersWaitsAfterCommit(ctx, result.Watermark)
	return result, nil
}

// countWinnersKeyedScannedCopies counts the pre-filter copies the identifier
// probe scanned, before the active-generation join discards the retired and
// superseded ones (#11308). It reads the persisted narrow table, which holds
// the supports probe output under #10880 PR-C1, so it reads no fact_records.
func countWinnersKeyedScannedCopies(ctx context.Context, tx db.Transaction) (int64, error) {
	return scanWinnersInt64(ctx, tx, countWinnersKeyedScannedCopiesSQL, "count scanned winner copies")
}

// winnersChunkTruncatedBy maps a chunk outcome to the truncation reason the
// tick reports: "" on a drained tick, so the log distinguishes a budget trip
// from an identifier-bound trip (Dec 6(ii)).
func winnersChunkTruncatedBy(chunk winnersChunkOutcome) string {
	switch {
	case chunk.scannedVolumeEscape:
		return contractsupply.WinnersChunkTruncatedByScannedVolume
	case chunk.Truncated && chunk.budgetTruncated:
		return contractsupply.WinnersChunkTruncatedByBoth
	case chunk.budgetTruncated:
		return contractsupply.WinnersChunkTruncatedByScannedCopies
	case chunk.Truncated:
		return contractsupply.WinnersChunkTruncatedByIdentifiers
	default:
		return ""
	}
}

// applyWinnersKeyed runs the keyed apply statement with the stamp candidate
// and reads its one row of counts into result. It drains and closes the
// cursor before returning, so the driver is done with it before the
// transaction commits.
func applyWinnersKeyed(
	ctx context.Context,
	tx db.Transaction,
	candidate time.Time,
	result *contractsupply.SupplyChainImpactWinnersResweep,
) error {
	return applyWinnersKeyedWithSQL(ctx, tx, candidate, result, applyWinnersKeyedSQL)
}

// applyWinnersKeyedWithSQL runs one keyed apply statement text with the stamp
// candidate and reads its one row of counts into result. The legacy and the
// TOP-1 applies share this scan shape; only the winner select differs.
func applyWinnersKeyedWithSQL(
	ctx context.Context,
	tx db.Transaction,
	candidate time.Time,
	result *contractsupply.SupplyChainImpactWinnersResweep,
	applySQL string,
) error {
	// The RETURNING watermark column reads the post-upsert value, so the
	// replaced value is read before the apply runs.
	previous, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, applySQL, candidate)
	if err != nil {
		return fmt.Errorf("apply supply chain impact winners keyed resweep: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("apply supply chain impact winners keyed resweep: %w", err)
		}
		return fmt.Errorf("apply supply chain impact winners keyed resweep: statement returned no counts")
	}
	// stamped is the post-upsert watermark; it is scanned for arity only.
	var stamped sql.NullTime
	if err := rows.Scan(&result.Inserted, &result.Updated, &result.Deleted, &result.Unchanged, &result.Keys, &stamped); err != nil {
		return fmt.Errorf("scan supply chain impact winners keyed counts: %w", err)
	}
	if rows.Next() {
		return fmt.Errorf("apply supply chain impact winners keyed resweep: statement returned more than one row")
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("apply supply chain impact winners keyed resweep: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close supply chain impact winners keyed counts: %w", err)
	}
	result.PreviousWatermark = previous
	return nil
}

// timePhase runs fn and records its wall time as one sample of phase on the
// tick-phase histogram and as a closed supply_chain_impact.winners_tick_phase
// span event on the active span, whether fn succeeded or failed (#9975). It
// adds timing around the statements fn runs and nothing else: no statement,
// lock or ordering changes. A failed phase also records its failure class when
// one classifies (deadlock, serialization_failure, or the Dec 7
// statement_timeout guard tripping) on both the write-conflicts counter and
// the span event's error_class attribute. With no Instruments it still emits
// the span event (a no-op when ctx carries no recording span).
func (s SupplyChainImpactWinnersStore) timePhase(ctx context.Context, phase string, fn func() error) error {
	started := time.Now()
	err := fn()
	elapsed := time.Since(started)
	s.Instruments.RecordSupplyChainImpactWinnersTickPhase(ctx, phase, elapsed)
	outcome := telemetry.SupplyChainImpactWinnersTickPhaseOutcomeOK
	var class string
	if err != nil {
		outcome = telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError
		class = winnersWriteConflictClass(err)
		if class == "" {
			class = winnersResweepTimeoutClass(err)
		}
		s.Instruments.RecordSupplyChainImpactWinnersWriteConflict(ctx, telemetry.SupplyChainImpactWinnersConflictSiteTick, class)
	}
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		attrs := make([]attribute.KeyValue, 0, 4)
		attrs = append(attrs,
			telemetry.AttrPhase(phase),
			attribute.Float64("duration_seconds", elapsed.Seconds()),
			telemetry.AttrOutcome(outcome),
		)
		if class != "" {
			attrs = append(attrs, attribute.String("error_class", class))
		}
		span.AddEvent(telemetry.SupplyChainImpactWinnersTickPhaseEvent, trace.WithAttributes(attrs...))
	}
	return err
}

// overKeyedCap reports whether idents is more than MaxIdentifiers or more than
// MaxKeyFraction of the stored winners.
func (s SupplyChainImpactWinnersStore) overKeyedCap(ctx context.Context, tx db.Transaction, idents int64) (bool, error) {
	maxIdents := int64(s.MaxIdentifiers)
	if maxIdents <= 0 {
		maxIdents = defaultWinnersKeyedMaxIdentifiers
	}
	if idents > maxIdents {
		return true, nil
	}
	fraction := s.MaxKeyFraction
	if fraction <= 0 {
		fraction = defaultWinnersKeyedMaxKeyFraction
	}
	stored, err := scanWinnersInt64(ctx, tx, winnersKeyedStoredEstimateSQL, "estimate stored winners")
	if err != nil {
		return false, err
	}
	return stored > 0 && float64(idents) > fraction*float64(stored), nil
}

var (
	_ contractsupply.SupplyChainImpactWinnersKeyedRebuilder = SupplyChainImpactWinnersStore{}
	_ contractsupply.SupplyChainImpactWinnersDirtyLogReader = SupplyChainImpactWinnersStore{}
	_ contractsupply.SupplyChainImpactWinnersCapturer       = (*supplyChainImpactTx)(nil)
)

// WinnersPostCommitWakeTimeout bounds the detached post-commit re-wake after a
// winners watermark transaction commits (#11250), matching
// AckPostCommitWakeTimeout and PostCommitExactPhaseWakeTimeout.
const WinnersPostCommitWakeTimeout = 5 * time.Second

// wakeWinnersWaitsAfterCommit re-runs the winners-watermark wake on the pool
// after a keyed, sharded, or full winners resweep transaction commits (#11250).
// A waiter that parked between the in-tx wake and Commit had a re-check that
// missed the uncommitted watermark and a wait row the in-tx wake could not see;
// this detached, bounded, best-effort re-wake reopens it immediately. A failure
// is logged at WARN and metered (outcome=error), never failing the already
// committed resweep.
func (s SupplyChainImpactWinnersStore) wakeWinnersWaitsAfterCommit(ctx context.Context, watermark time.Time) {
	if s.skipWinnersPostCommitWake || watermark.IsZero() {
		return
	}
	s.wakeWinnersWaitsAfterCommitWithin(ctx, watermark, WinnersPostCommitWakeTimeout)
}

// wakeWinnersWaitsAfterCommitWithin is wakeWinnersWaitsAfterCommit with an
// explicit timeout bound for unit tests.
func (s SupplyChainImpactWinnersStore) wakeWinnersWaitsAfterCommitWithin(
	ctx context.Context,
	watermark time.Time,
	timeout time.Duration,
) {
	execDB, ok := s.DB.(db.ExecQueryer)
	if !ok {
		return
	}
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if _, err := reducerqueue.WakeWinnersWatermark(wakeCtx, execDB, s.Instruments, telemetry.WaitingWakeSiteWinnersPostCommit,
		watermark.UTC(), time.Now().UTC()); err != nil {
		slog.WarnContext(context.WithoutCancel(ctx),
			"winners post-commit waiting wake failed; the audit and backstop still bound the miss",
			slog.String("queue", "reducer"),
			slog.String("op", "winners_post_commit_wake"),
			slog.String("error", err.Error()),
			slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError),
		)
	}
}
