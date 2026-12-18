// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	groupedOperation   = "search_file_content_grouped_any_repo"
	unorderedOperation = "search_file_content_unordered_any_repo"
)

// sourceOnlyPred is the partial-index predicate of migration 525, emitted
// verbatim so the planner can choose
// content_files_source_content_lower_trgm_idx (#12975).
var sourceOnlyPred = migrations.ContentFilesSourceOnlyPredicateSQL("")

// groupedSQL builds the per-repo aggregate. A non-empty pred is the
// source-only partial predicate; empty searches the full index. Binds: $1
// pattern, $2 limit, $3 offset, $4 language, $5 path-prefix pattern.
func groupedSQL(pred string) string {
	where := "WHERE content_lower LIKE '%' || lower($1) || '%'"
	if pred != "" {
		where += "\n  AND " + pred
	}
	return "\nSELECT repo_id, count(*)::bigint AS match_count\n" +
		"FROM content_files\n" +
		where + "\n" +
		"  AND ($4 = '' OR coalesce(language, '') = $4)\n" +
		"  AND ($5 = '' OR relative_path LIKE $5)\n" +
		"GROUP BY repo_id\n" +
		"ORDER BY match_count DESC, repo_id ASC\n" +
		"LIMIT $2::bigint OFFSET $3::bigint"
}

// unorderedSQL builds the trigram-first unordered statement with no ORDER
// BY. Binds: $1 pattern, $2 limit, $3 language, $4 path-prefix pattern.
func unorderedSQL(pred string) string {
	where := "WHERE content_lower LIKE '%' || lower($1) || '%'"
	if pred != "" {
		where += "\n  AND " + pred
	}
	return "\nSELECT " + columnsFromContent + "\n" +
		"FROM content_files\n" +
		where + "\n" +
		"  AND ($3 = '' OR coalesce(language, '') = $3)\n" +
		"  AND ($4 = '' OR relative_path LIKE $4)\n" +
		"LIMIT $2::bigint"
}

var (
	groupedFirstSQL       = groupedSQL(sourceOnlyPred)
	groupedFirstFullSQL   = groupedSQL("")
	unorderedFirstSQL     = unorderedSQL(sourceOnlyPred)
	unorderedFirstFullSQL = unorderedSQL("")
)

// FastPathStatementSet exposes the SQL statements issued by the grouped and
// unordered fast paths for contract inspection tests.
type FastPathStatementSet struct {
	GroupedFirst       string
	GroupedFirstFull   string
	UnorderedFirst     string
	UnorderedFirstFull string
	DisableIndexScan   string
}

// FastPathStatements returns the SQL statements used by SearchGrouped and
// SearchUnordered.
func FastPathStatements() FastPathStatementSet {
	return FastPathStatementSet{
		GroupedFirst:       groupedFirstSQL,
		GroupedFirstFull:   groupedFirstFullSQL,
		UnorderedFirst:     unorderedFirstSQL,
		UnorderedFirstFull: unorderedFirstFullSQL,
		DisableIndexScan:   disableIndexScanSQL,
	}
}

// SearchGrouped aggregates matching content_files counts per repo_id ordered
// by match_count DESC, repo_id ASC inside the configured work budget. Patterns
// without an extractable trigram are refused so PostgreSQL never runs an
// unindexed full-table sequential scan.
func (s *Searcher) SearchGrouped(
	ctx context.Context,
	pattern string,
	limit, offset int,
) (querycontract.FileSearchGroupPage, error) {
	return s.SearchGroupedWithOptions(ctx, pattern, limit, offset, SearchOptions{})
}

// SearchGroupedWithOptions is SearchGrouped with the #12975 options: by
// default the source-only partial index, with IncludeLockfiles on the full
// index, plus the language and path-prefix filters.
func (s *Searcher) SearchGroupedWithOptions(
	ctx context.Context,
	pattern string,
	limit, offset int,
	opts SearchOptions,
) (querycontract.FileSearchGroupPage, error) {
	if pattern == "" {
		return querycontract.FileSearchGroupPage{}, errors.New("unscoped grouped search: pattern is required")
	}
	if !patternHasTrigram(pattern) {
		return querycontract.FileSearchGroupPage{}, errors.New("unscoped grouped search: pattern must contain at least one trigram")
	}
	if limit < 1 {
		return querycontract.FileSearchGroupPage{}, fmt.Errorf("unscoped grouped search: limit %d must be at least 1", limit)
	}
	if offset < 0 {
		return querycontract.FileSearchGroupPage{}, fmt.Errorf("unscoped grouped search: offset %d must not be negative", offset)
	}

	stmt := groupedFirstSQL
	if opts.IncludeLockfiles {
		stmt = groupedFirstFullSQL
	}
	var groups []querycontract.RepoContentMatchGroup
	args := []any{execMode, querycontract.EscapeLikeLiteral(pattern), int64(limit + 1), int64(offset)}
	args = append(args, opts.filterArgs()...)
	partial, err := s.runFastPath(ctx, fileFastPathIdentity, groupedOperation, attribute.String("search.group_by", "repo_id"), limit+1, stmt, args, func(rows db.Rows) error {
		for rows.Next() {
			var g querycontract.RepoContentMatchGroup
			if err := rows.Scan(&g.RepoID, &g.MatchCount); err != nil {
				return fmt.Errorf("scan grouped content row: %w", err)
			}
			groups = append(groups, g)
		}
		return rows.Err()
	}, func() int64 { return 0 })
	if err != nil {
		return querycontract.FileSearchGroupPage{}, err
	}
	if partial != nil {
		return querycontract.FileSearchGroupPage{
			Groups:               []querycontract.RepoContentMatchGroup{},
			More:                 false,
			Partial:              partial,
			DocumentsNotSearched: countUnknown,
		}, nil
	}
	more := len(groups) > limit
	if more {
		groups = groups[:limit]
	}
	if groups == nil {
		groups = []querycontract.RepoContentMatchGroup{}
	}
	return querycontract.FileSearchGroupPage{
		Groups:               groups,
		More:                 more,
		DocumentsNotSearched: 0,
	}, nil
}

// SearchUnordered runs an unscoped file search without key ordering. When
// pattern carries a trigram it issues one bounded trigram-first query with no
// ORDER BY; otherwise it falls back to the existing ordered bounded walk so
// short patterns never force a full sequential scan.
func (s *Searcher) SearchUnordered(
	ctx context.Context,
	pattern string,
	limit int,
) (querycontract.FileSearchPage, error) {
	return s.SearchUnorderedWithOptions(ctx, pattern, limit, SearchOptions{})
}

// SearchUnorderedWithOptions is SearchUnordered with the #12975 options.
func (s *Searcher) SearchUnorderedWithOptions(
	ctx context.Context,
	pattern string,
	limit int,
	opts SearchOptions,
) (querycontract.FileSearchPage, error) {
	if pattern == "" {
		return querycontract.FileSearchPage{}, errors.New("unscoped unordered search: pattern is required")
	}
	if limit < 1 {
		return querycontract.FileSearchPage{}, fmt.Errorf("unscoped unordered search: limit %d must be at least 1", limit)
	}
	if !patternHasTrigram(pattern) {
		page, err := s.SearchWithOptions(ctx, pattern, limit, 0, querycontract.SearchCursor{}, opts)
		if err != nil {
			return querycontract.FileSearchPage{}, err
		}
		if page.Partial != nil {
			page.Partial.Cursor = querycontract.SearchCursor{}
			if page.Partial.Progressed {
				page.Partial.Hint = `order="unordered" is not cursor-resumable; add repo_id (repo_ids in the MCP tool) to scope the search, or use order="ordered" with cursor to resume`
			} else {
				page.Partial.Hint = `this call scanned no rows inside the budget and order="unordered" is not cursor-resumable: add repo_id (repo_ids in the MCP tool) to scope the search, raise budget_ms (100..10000), or ask the operator to raise ESHU_CONTENT_SEARCH_BUDGET_MS`
			}
		}
		return page, nil
	}

	stmt := unorderedFirstSQL
	if opts.IncludeLockfiles {
		stmt = unorderedFirstFullSQL
	}
	var files []querycontract.FileContent
	args := []any{execMode, querycontract.EscapeLikeLiteral(pattern), int64(limit + 1)}
	args = append(args, opts.filterArgs()...)
	partial, err := s.runFastPath(ctx, fileFastPathIdentity, unorderedOperation, attribute.String("search.order", "unordered"), limit+1, stmt, args, func(rows db.Rows) error {
		for rows.Next() {
			var file querycontract.FileContent
			if err := rows.Scan(
				&file.RepoID,
				&file.RelativePath,
				&file.CommitSHA,
				&file.Content,
				&file.ContentHash,
				&file.LineCount,
				&file.Language,
				&file.ArtifactType,
			); err != nil {
				return fmt.Errorf("scan unordered content row: %w", err)
			}
			files = append(files, file)
		}
		return rows.Err()
	}, func() int64 {
		if len(files) > limit {
			return countUnknown
		}
		return 0
	})
	if err != nil {
		return querycontract.FileSearchPage{}, err
	}
	if partial != nil {
		return querycontract.FileSearchPage{
			Files:                []querycontract.FileContent{},
			More:                 false,
			Partial:              partial,
			DocumentsNotSearched: countUnknown,
		}, nil
	}
	more := len(files) > limit
	notSearched := int64(0)
	if more {
		files = files[:limit]
		notSearched = countUnknown
	}
	if files == nil {
		files = []querycontract.FileContent{}
	}
	return querycontract.FileSearchPage{
		Files:                files,
		More:                 more,
		DocumentsNotSearched: notSearched,
	}, nil
}

// fastPathIdentity names the table a fast path reads and the partial log
// line it emits, so the file and entity fast paths share one runner.
type fastPathIdentity struct {
	table          string
	partialMessage string
	partialEvent   string
	// lowerReadiness runs the stored-lowercase readiness check; only the
	// file fast paths read content_lower.
	lowerReadiness bool
}

var fileFastPathIdentity = fastPathIdentity{
	table:          fileShape.table,
	partialMessage: fileShape.partialMessage,
	partialEvent:   fileShape.partialEvent,
	lowerReadiness: true,
}

func (s *Searcher) runFastPath(
	ctx context.Context,
	id fastPathIdentity,
	operation string,
	modeAttr attribute.KeyValue,
	want int,
	querySQL string,
	args []any,
	scanFn func(db.Rows) error,
	notSearchedOnDone func() int64,
) (*querycontract.SearchPartial, error) {
	budget := s.Budget
	if budget <= 0 {
		budget = DefaultBudget
	}
	budget = max(budget, time.Millisecond)
	now := s.Now
	if now == nil {
		now = time.Now
	}

	ctx, span := s.startSpan(ctx, id.table, operation)
	defer span.End()

	tx, err := s.Store.BeginReadOnlySnapshot(ctx)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("begin unscoped fast-path snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	start := now()
	if err := execTx(ctx, tx, readinessSQL); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("check content substring index readiness: %w", err)
	}
	if id.lowerReadiness {
		if err := execTx(ctx, tx, lowerReadinessSQL); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("check content lowercase index readiness: %w", err)
		}
	}
	if err := execTx(ctx, tx, setTimeoutSQL, execMode, fmt.Sprintf("%dms", budget.Milliseconds())); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("set fast-path statement timeout: %w", err)
	}
	if err := execTx(ctx, tx, savepointSQL); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("create fast-path savepoint: %w", err)
	}
	if err := execTx(ctx, tx, disableIndexScanSQL); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("disable index scan for fast path: %w", err)
	}

	rows, queryErr := tx.QueryContext(ctx, querySQL, args...)
	if queryErr == nil {
		scanErr := scanFn(rows)
		if closeErr := rows.Close(); scanErr == nil {
			scanErr = closeErr
		}
		queryErr = scanErr
	}
	if queryErr != nil {
		var pgErr *pgconn.PgError
		if !errors.As(queryErr, &pgErr) || pgErr.Code != queryCanceledCode {
			span.RecordError(queryErr)
			return nil, fmt.Errorf("query fast-path %s: %w", id.table, queryErr)
		}
		if err := execTx(ctx, tx, rollbackToSQL); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("rollback fast-path savepoint: %w", err)
		}
		if err := execTx(ctx, tx, releaseSQL); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("release fast-path savepoint: %w", err)
		}
		if err := tx.Commit(); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("commit fast-path partial snapshot: %w", err)
		}
		elapsed := now().Sub(start)
		overrun := max(elapsed-budget, time.Duration(0))
		partial := &querycontract.SearchPartial{
			Reason:    querycontract.SearchPartialCandidateBudgetExceeded,
			BudgetMS:  budget.Milliseconds(),
			ElapsedMS: elapsed.Milliseconds(),
			OverrunMS: overrun.Milliseconds(),
			Hint:      querycontract.SearchPartialNoProgressHint,
		}
		s.recordFastPath(ctx, span, id, operation, modeAttr, want, budget, elapsed, overrun, outcomePartial, countUnknown, partial)
		return partial, nil
	}

	if err := execTx(ctx, tx, releaseSQL); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("release fast-path savepoint: %w", err)
	}
	if err := execTx(ctx, tx, restoreIndexScanSQL); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("restore index scan after fast path: %w", err)
	}
	if err := tx.Commit(); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("commit fast-path snapshot: %w", err)
	}

	elapsed := now().Sub(start)
	notSearched := notSearchedOnDone()
	outcome := outcomeExact
	if notSearched == 0 {
		outcome = outcomeExhausted
	}
	s.recordFastPath(ctx, span, id, operation, modeAttr, want, budget, elapsed, 0, outcome, notSearched, nil)
	return nil, nil
}

func execTx(ctx context.Context, tx db.ReadTransaction, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (s *Searcher) recordFastPath(
	ctx context.Context,
	span interface{ SetAttributes(...attribute.KeyValue) },
	id fastPathIdentity,
	operation string,
	modeAttr attribute.KeyValue,
	want int,
	budget, elapsed, overrun time.Duration,
	result outcome,
	notSearched int64,
	partial *querycontract.SearchPartial,
) {
	span.SetAttributes(
		attribute.String("search.scope", "unscoped"),
		modeAttr,
		attribute.Int64("search.budget_ms", budget.Milliseconds()),
		attribute.Int64("search.elapsed_ms", elapsed.Milliseconds()),
		attribute.Int64("search.overrun_ms", overrun.Milliseconds()),
		attribute.String("search.outcome", string(result)),
		attribute.Bool("search.cursor_present", false),
		attribute.Bool("search.progressed", false),
		attribute.Int("search.want", want),
		attribute.Int64("search.documents_not_searched", notSearched),
	)
	if inst := s.Instruments; inst != nil {
		table := metric.WithAttributes(telemetry.AttrTable(id.table))
		byOutcome := metric.WithAttributes(telemetry.AttrTable(id.table), telemetry.AttrOutcome(string(result)))
		inst.ContentSearchUnscoped.Add(ctx, 1, byOutcome)
		inst.ContentSearchUnscopedDuration.Record(ctx, elapsed.Seconds(), byOutcome)
		inst.ContentSearchUnscopedOverrun.Record(ctx, overrun.Seconds(), table)
		if partial != nil {
			inst.ContentSearchNoProgress.Add(ctx, 1, table)
		}
	}
	if partial == nil {
		return
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	modeKey := strings.TrimPrefix(string(modeAttr.Key), "search.")
	logger.LogAttrs(ctx, slog.LevelInfo, id.partialMessage,
		slog.String("event_name", id.partialEvent),
		slog.String("operation", operation),
		slog.String(modeKey, modeAttr.Value.AsString()),
		slog.String("reason", partial.Reason),
		slog.Int64("budget_ms", partial.BudgetMS),
		slog.Int64("elapsed_ms", partial.ElapsedMS),
		slog.Int64("overrun_ms", partial.OverrunMS),
		slog.Int64("documents_not_searched", notSearched),
		slog.Bool("progressed", false),
	)
}
