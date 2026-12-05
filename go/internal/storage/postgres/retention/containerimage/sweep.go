// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Statement stages for fault-injection tests.
const (
	stageSetLockTimeout = "set_lock_timeout"
	stageTryLock        = "try_lock"
	stageClassify       = "classify"
	stageDeleteSupports = "delete_supports"
	stageDeleteSets     = "delete_sets"
	stageSettle         = "settle"
)

// Options configures one container-image support retention pass.
type Options struct {
	// Deletes enables destructive deletion. False (default) runs TakeCensus
	// only and sends no DELETE.
	Deletes bool
	// RowCap bounds total rows deleted across the pass (DefaultRowCap when not
	// positive). The first batch always runs.
	RowCap int64
	// Deadline bounds wall time of the batch loop; zero means none.
	Deadline time.Time
	// GraceWindow protects recently created unreferenced support sets
	// (DefaultGraceWindow = 1h when not positive).
	GraceWindow time.Duration
	// BatchSets is the support sets per batch (BatchSets when not positive).
	BatchSets int
	// BatchRows is the child support rows deleted per batch transaction. Values
	// <= 0 or > BatchRows (10,000) are clamped to BatchRows.
	BatchRows int
	// Logger receives per-batch commit and yield lines when non-nil.
	Logger *slog.Logger
	// Tracer wraps the pass in a span with per-batch events when non-nil.
	Tracer trace.Tracer

	afterStatement func(stage string) error
	now            func() time.Time
}

// Result summarizes one container-image support retention pass.
type Result struct {
	Census          Census
	CensusSucceeded bool
	RowsSwept       map[string]int64
	SetsSwept       int
	Skipped         map[string]int
	Batches         int
	Capped          string
	SweepDuration   time.Duration
}

type sweeper struct {
	database       db.Beginner
	afterStatement func(stage string) error
	graceMicros    int64
	batchRows      int
}

type batchOutcome struct {
	committed  bool
	swept      int
	rows       map[string]int64
	busy       int
	ineligible int
	timedOut   int
	continued  []string
	duration   time.Duration
}

func (o batchOutcome) total() int64 {
	var n int64
	for _, rows := range o.rows {
		n += rows
	}
	return n
}

// Sweep runs the read-only census and, when opts.Deletes is true, deletes
// unreferenced container-image support sets older than the grace window in
// wait-free bounded transactions (<= 10,000 child rows/tx).
func Sweep(ctx context.Context, database db.Beginner, opts Options) (Result, error) {
	result := Result{
		RowsSwept: map[string]int64{SupportsTable: 0, SupportSetsTable: 0},
		Skipped:   map[string]int{SkipLockBusy: 0, SkipLockTimeout: 0, SkipIneligible: 0},
	}
	now := opts.now
	if now == nil {
		now = time.Now
	}
	grace := normalizeGraceWindow(opts.GraceWindow)
	ctx, finish := startSpan(ctx, opts.Tracer, opts.Deletes)
	var err error
	defer func() { finish(&result, err) }()

	census, err := TakeCensus(ctx, database, grace)
	if err != nil {
		return result, err
	}
	result.Census = census
	result.CensusSucceeded = true
	if !opts.Deletes || len(census.Sets) == 0 {
		return result, nil
	}

	size := opts.BatchSets
	if size <= 0 {
		size = BatchSets
	}
	rowCap := opts.RowCap
	if rowCap <= 0 {
		rowCap = DefaultRowCap
	}
	batchRows := opts.BatchRows
	if batchRows <= 0 || batchRows > BatchRows {
		batchRows = BatchRows
	}
	s := &sweeper{
		database:       database,
		afterStatement: opts.afterStatement,
		graceMicros:    grace.Microseconds(),
		batchRows:      batchRows,
	}
	started := now()
	var rows int64
	attempted := false
	list := census.Sets
walk:
	for start := 0; start < len(list); start += size {
		batch := list[start:min(start+size, len(list))]
		for len(batch) > 0 {
			if attempted {
				if rows >= rowCap {
					result.Capped = CapRows
					break walk
				}
				if !opts.Deadline.IsZero() && !now().Before(opts.Deadline) {
					result.Capped = CapDeadline
					break walk
				}
			}
			if err = ctx.Err(); err != nil {
				err = fmt.Errorf("container image support retention sweep: %w", err)
				break walk
			}
			attempted = true
			var outcome batchOutcome
			outcome, err = s.runBatch(ctx, batch)
			if err != nil {
				break walk
			}
			result.Skipped[SkipLockBusy] += outcome.busy
			result.Skipped[SkipIneligible] += outcome.ineligible
			result.Skipped[SkipLockTimeout] += outcome.timedOut
			if outcome.committed {
				for table, n := range outcome.rows {
					result.RowsSwept[table] += n
					rows += n
				}
				result.SetsSwept += outcome.swept
				result.Batches++
				logBatch(ctx, opts.Logger, outcome)
				addBatchEvent(ctx, outcome)
			} else {
				logYield(ctx, opts.Logger, outcome, len(batch))
			}
			batch = outcome.continued
		}
	}
	result.SweepDuration = now().Sub(started)
	if err == nil && result.Capped == "" && census.Saturated {
		result.Capped = CapList
	}
	return result, err
}

func (s *sweeper) runBatch(ctx context.Context, batch []string) (batchOutcome, error) {
	started := time.Now()
	outcome := batchOutcome{rows: map[string]int64{}}
	tx, err := s.database.Begin(ctx)
	if err != nil {
		return outcome, fmt.Errorf("container image support retention: begin batch: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	fail := func(stage string, err error) (batchOutcome, error) {
		if isLockTimeout(err) {
			return batchOutcome{rows: map[string]int64{}, timedOut: len(batch), duration: time.Since(started)}, nil
		}
		return batchOutcome{rows: map[string]int64{}, duration: time.Since(started)},
			fmt.Errorf("container image support retention: %s: %w", stage, err)
	}

	if _, err := tx.ExecContext(ctx, setLockTimeoutQuery, lockTimeoutSetting); err != nil {
		return fail("set lock_timeout", err)
	}
	if err := s.hook(stageSetLockTimeout); err != nil {
		return fail("set lock_timeout", err)
	}

	locked, busy, err := tryLock(ctx, tx, batch)
	if err != nil {
		return fail("try lock", err)
	}
	outcome.busy += busy
	if err := s.hook(stageTryLock); err != nil {
		return fail("try lock", err)
	}
	if len(locked) == 0 {
		outcome.duration = time.Since(started)
		return outcome, nil
	}

	claimed, held, ineligible, err := classify(ctx, tx, locked, s.graceMicros)
	if err != nil {
		return fail("classify", err)
	}
	outcome.busy += held
	outcome.ineligible += ineligible
	if err := s.hook(stageClassify); err != nil {
		return fail("classify", err)
	}
	if len(claimed) == 0 {
		outcome.duration = time.Since(started)
		return outcome, nil
	}

	supportsRes, err := tx.ExecContext(ctx, deleteSupportsQuery, claimed, s.graceMicros, s.batchRows)
	if err != nil {
		return fail(stageDeleteSupports, err)
	}
	supportsDeleted, err := supportsRes.RowsAffected()
	if err != nil {
		return fail(stageDeleteSupports, err)
	}
	outcome.rows[SupportsTable] = supportsDeleted
	cut := supportsDeleted >= int64(s.batchRows)
	if err := s.hook(stageDeleteSupports); err != nil {
		return fail(stageDeleteSupports, err)
	}

	setsRes, err := tx.ExecContext(ctx, deleteSetsQuery, claimed, s.graceMicros)
	if err != nil {
		return fail(stageDeleteSets, err)
	}
	setsDeleted, err := setsRes.RowsAffected()
	if err != nil {
		return fail(stageDeleteSets, err)
	}
	outcome.rows[SupportSetsTable] = setsDeleted
	if err := s.hook(stageDeleteSets); err != nil {
		return fail(stageDeleteSets, err)
	}

	left, err := settle(ctx, tx, claimed)
	if err != nil {
		return fail("settle", err)
	}
	if err := s.hook(stageSettle); err != nil {
		return fail("settle", err)
	}
	outcome.swept = len(claimed) - len(left)
	if cut {
		outcome.continued = left
	} else {
		outcome.busy += len(left)
	}
	if outcome.swept == 0 && outcome.total() == 0 {
		outcome.rows = map[string]int64{}
		outcome.duration = time.Since(started)
		return outcome, nil
	}
	if err := tx.Commit(); err != nil {
		return fail("commit", err)
	}
	committed = true
	outcome.committed = true
	outcome.duration = time.Since(started)
	return outcome, nil
}

func tryLock(ctx context.Context, q db.Queryer, batch []string) (locked []string, busy int, err error) {
	rows, err := q.QueryContext(ctx, tryLockQuery, batch)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var setIDHex string
		var got bool
		if err := rows.Scan(&setIDHex, &got); err != nil {
			return nil, 0, err
		}
		if got {
			locked = append(locked, setIDHex)
		} else {
			busy++
		}
	}
	return locked, busy, rows.Err()
}

func classify(
	ctx context.Context,
	q db.Queryer,
	locked []string,
	graceMicros int64,
) (claimed []string, held, ineligible int, err error) {
	rows, err := q.QueryContext(ctx, classifyQuery, locked, graceMicros)
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var setIDHex string
		var predicatesHold, isClaimed bool
		if err := rows.Scan(&setIDHex, &predicatesHold, &isClaimed); err != nil {
			return nil, 0, 0, err
		}
		switch {
		case isClaimed:
			claimed = append(claimed, setIDHex)
		case predicatesHold:
			held++
		default:
			ineligible++
		}
	}
	return claimed, held, ineligible, rows.Err()
}

func settle(ctx context.Context, q db.Queryer, claimed []string) ([]string, error) {
	rows, err := q.QueryContext(ctx, settleQuery, claimed)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	pending := make(map[string]struct{}, len(claimed))
	for _, id := range claimed {
		pending[id] = struct{}{}
	}
	got := make(map[string]struct{})
	for rows.Next() {
		var setIDHex string
		if err := rows.Scan(&setIDHex); err != nil {
			return nil, err
		}
		if _, ok := pending[setIDHex]; ok {
			delete(pending, setIDHex)
			got[setIDHex] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var left []string
	for _, id := range claimed {
		if _, ok := got[id]; ok {
			left = append(left, id)
		}
	}
	return left, nil
}

func (s *sweeper) hook(stage string) error {
	if s.afterStatement == nil {
		return nil
	}
	return s.afterStatement(stage)
}

func isLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

func startSpan(ctx context.Context, tracer trace.Tracer, deletes bool) (context.Context, func(*Result, error)) {
	if tracer == nil {
		return ctx, func(*Result, error) {}
	}
	ctx, span := tracer.Start(ctx, telemetry.SpanGenerationRetentionContainerImageSupportSweep)
	span.SetAttributes(attribute.Bool("deletes_enabled", deletes))
	return ctx, func(result *Result, err error) {
		span.SetAttributes(
			attribute.Int64("unreferenced_sets_listed", result.Census.UnreferencedSets),
			attribute.Bool("census_saturated", result.Census.Saturated),
			attribute.Int("sets_swept", result.SetsSwept),
			attribute.Int("batches", result.Batches),
			attribute.String("capped", result.Capped),
		)
		if err != nil {
			span.RecordError(err)
		}
		span.End()
	}
}

func addBatchEvent(ctx context.Context, outcome batchOutcome) {
	trace.SpanFromContext(ctx).AddEvent(telemetry.GenerationRetentionContainerImageSupportBatchEvent, trace.WithAttributes(
		attribute.Int("sets", outcome.swept),
		attribute.Int64("support_rows", outcome.rows[SupportsTable]),
		attribute.Int64("support_set_rows", outcome.rows[SupportSetsTable]),
		attribute.Float64("duration_seconds", outcome.duration.Seconds()),
	))
}

func logBatch(ctx context.Context, logger *slog.Logger, outcome batchOutcome) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, "generation retention container image support batch committed",
		slog.Int("batch_sets", outcome.swept),
		slog.Int("batch_continued", len(outcome.continued)),
		slog.Int64("support_rows", outcome.rows[SupportsTable]),
		slog.Int64("support_set_rows", outcome.rows[SupportSetsTable]),
		slog.Int64("batch_rows_deleted", outcome.rows[SupportsTable]+outcome.rows[SupportSetsTable]),
		slog.Float64("duration_ms", float64(outcome.duration.Microseconds())/1000),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

func logYield(ctx context.Context, logger *slog.Logger, outcome batchOutcome, size int) {
	if logger == nil {
		return
	}
	level := slog.LevelInfo
	if outcome.timedOut > 0 {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, "generation retention container image support batch left for a later pass",
		slog.Int("batch_sets", size),
		slog.Int("lock_busy", outcome.busy),
		slog.Int("lock_timeout", outcome.timedOut),
		slog.Int("ineligible", outcome.ineligible),
		slog.Float64("duration_ms", float64(outcome.duration.Microseconds())/1000),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}
