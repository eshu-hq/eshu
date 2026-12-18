// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Beginner opens the guarded read-only repeatable-read transaction one search
// runs in. db.ReadStore satisfies it.
type Beginner interface {
	BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error)
}

// Searcher answers file-content substring searches that carry no repository
// filter, inside a work budget. Fields other than Store and Budget are
// optional.
type Searcher struct {
	// Store opens the read transaction.
	Store Beginner
	// Budget is the requested SQL work budget; zero means DefaultBudget.
	Budget time.Duration
	// Now is the clock; nil means time.Now. Tests inject a fake clock.
	Now func() time.Time
	// Tracer records the search span; nil records nothing.
	Tracer trace.Tracer
	// Instruments records the outcome counters and the elapsed histogram; nil
	// records nothing.
	Instruments *telemetry.Instruments
	// Logger receives one line per partial result; nil means slog.Default().
	Logger *slog.Logger
}

// Search runs one budgeted search. limit is the page size and offset the
// number of matches to skip; cursor, when non-zero, starts the walk strictly
// after that key. pattern is the raw substring: it is matched literally
// (%, _, and \ are ordinary characters, #10604), while trigram
// classification and telemetry keep reading this raw form and only the SQL
// binds see the escaped literal.
//
// The whole search is one REPEATABLE READ READ ONLY transaction whose first
// statement is the substring-index readiness check; a readiness failure is
// returned with its SQLSTATE intact so the caller can map it to the 503-class
// answer. A page the budget could not complete is returned with a non-nil
// Partial, never as an error.
func (s *Searcher) Search(
	ctx context.Context,
	pattern string,
	limit, offset int,
	cursor querycontract.SearchCursor,
) (querycontract.FileSearchPage, error) {
	return s.SearchWithOptions(ctx, pattern, limit, offset, cursor, SearchOptions{})
}

// SearchWithOptions is Search with the optional language and path-prefix
// filters (#12975). The ordered walk always searches every file the filters
// admit, lockfiles included: IncludeLockfiles has no effect here because
// nothing is excluded on this route.
func (s *Searcher) SearchWithOptions(
	ctx context.Context,
	pattern string,
	limit, offset int,
	cursor querycontract.SearchCursor,
	opts SearchOptions,
) (querycontract.FileSearchPage, error) {
	if pattern == "" {
		return querycontract.FileSearchPage{}, errors.New("unscoped search: pattern is required")
	}
	if limit < 1 {
		return querycontract.FileSearchPage{}, fmt.Errorf("unscoped search: limit %d must be at least 1", limit)
	}
	if offset < 0 {
		return querycontract.FileSearchPage{}, fmt.Errorf("unscoped search: offset %d must not be negative", offset)
	}
	rows, more, p, err := search(ctx, s, &fileShape, pattern, limit, offset, cursor, opts)
	if err != nil {
		return querycontract.FileSearchPage{}, err
	}
	return filePage(rows, more, p), nil
}

// search runs one budgeted walk over one table shape: it opens the snapshot,
// runs the readiness check and the phases, records the operator signals, and
// returns the page rows, whether a match exists past the page, and the
// partial view when the budget ended the walk first. The caller has
// validated pattern, limit and offset.
func search[R any, K key](
	ctx context.Context,
	s *Searcher,
	sh *shape[R, K],
	pattern string,
	limit, offset int,
	cursor K,
	opts SearchOptions,
) ([]R, bool, *partial[K], error) {
	budget := s.Budget
	if budget <= 0 {
		budget = DefaultBudget
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}

	ctx, span := s.startSpan(ctx, sh.table, sh.operation)
	defer span.End()

	tx, err := s.Store.BeginReadOnlySnapshot(ctx)
	if err != nil {
		span.RecordError(err)
		return nil, false, nil, fmt.Errorf("begin %s snapshot: %w", sh.name, err)
	}
	defer func() { _ = tx.Rollback() }()

	w := &walk[R, K]{
		tx:        tx,
		shape:     sh,
		plan:      newPlan(budget, sh.figures),
		now:       now,
		pattern:   pattern,
		want:      offset + limit + 1,
		cursor:    cursor,
		requested: cursor,
		start:     now(),
	}
	if sh.fileFilters {
		w.filterArgs = opts.filterArgs()
	}
	if err := w.exec(ctx, readinessSQL); err != nil {
		span.RecordError(err)
		return nil, false, nil, fmt.Errorf("check content substring index readiness: %w", err)
	}
	if sh.readinessExtra != "" {
		if err := w.exec(ctx, sh.readinessExtra); err != nil {
			span.RecordError(err)
			return nil, false, nil, fmt.Errorf("check content lowercase index readiness: %w", err)
		}
	}
	if err := w.run(ctx); err != nil {
		span.RecordError(err)
		return nil, false, nil, fmt.Errorf("search unscoped %s: %w", sh.subject, err)
	}
	if !w.finished && sh.countAfter != "" {
		w.countNotSearched(ctx)
	}
	rows, more, p := w.page(offset, limit)
	record(ctx, s, span, w, p, !cursor.IsZero())
	return rows, more, p, nil
}
