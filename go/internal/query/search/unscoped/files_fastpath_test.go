// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fastPathQueryCall struct {
	sql      string
	args     []any
	execMode bool
}

type fastPathFakeDB struct {
	clock      *fakeClock
	readyErr   error
	rows       [][]any
	queryErr   error
	queryCost  time.Duration
	calls      []fastPathQueryCall
	aborted    bool
	indexOff   bool
	timeoutSet string
	committed  bool
	rolledBack bool
}

func newFastPathFakeDB(rows [][]any) *fastPathFakeDB {
	return &fastPathFakeDB{
		clock: newFakeClock(),
		rows:  rows,
	}
}

func (f *fastPathFakeDB) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return f, nil
}

func (f *fastPathFakeDB) Commit() error {
	f.committed = true
	return nil
}

func (f *fastPathFakeDB) Rollback() error {
	f.rolledBack = true
	return nil
}

func (f *fastPathFakeDB) QueryRowContext(context.Context, string, ...any) db.Row { return nil }

func (f *fastPathFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	execMode := false
	if len(args) > 0 {
		if m, ok := args[0].(pgx.QueryExecMode); ok && m == pgx.QueryExecModeExec {
			execMode = true
			args = args[1:]
		}
	}
	f.calls = append(f.calls, fastPathQueryCall{sql: query, args: args, execMode: execMode})
	trimmed := strings.TrimSpace(query)
	if f.aborted && !strings.HasPrefix(trimmed, "ROLLBACK TO SAVEPOINT") {
		return nil, &pgconn.PgError{Code: "25P02", Message: "current transaction is aborted"}
	}
	switch {
	case strings.Contains(trimmed, "eshu_require_content_"):
		if f.readyErr != nil {
			return nil, f.readyErr
		}
		return newFakeRows(nil), nil
	case strings.HasPrefix(trimmed, "SELECT set_config('statement_timeout'"):
		if len(args) > 0 {
			f.timeoutSet, _ = args[0].(string)
		}
		return newFakeRows(nil), nil
	case strings.HasPrefix(trimmed, "SAVEPOINT"):
		return newFakeRows(nil), nil
	case strings.HasPrefix(trimmed, "ROLLBACK TO SAVEPOINT"):
		f.aborted = false
		f.indexOff = false
		return newFakeRows(nil), nil
	case strings.HasPrefix(trimmed, "RELEASE SAVEPOINT"):
		return newFakeRows(nil), nil
	case trimmed == "SET LOCAL enable_indexscan = off":
		f.indexOff = true
		return newFakeRows(nil), nil
	case trimmed == "RESET enable_indexscan":
		f.indexOff = false
		return newFakeRows(nil), nil
	default:
		if f.queryCost > 0 {
			f.clock.advance(f.queryCost)
		}
		if f.queryErr != nil {
			var pgErr *pgconn.PgError
			if errors.As(f.queryErr, &pgErr) && pgErr.Code == "57014" {
				f.aborted = true
			}
			return nil, f.queryErr
		}
		return newFakeRows(f.rows), nil
	}
}

func (f *fastPathFakeDB) mainCall(t *testing.T) fastPathQueryCall {
	t.Helper()
	for _, call := range f.calls {
		if strings.Contains(call.sql, "FROM content_files") {
			return call
		}
	}
	t.Fatalf("no FROM content_files query recorded in calls: %+v", f.calls)
	return fastPathQueryCall{}
}

func TestSearchGroupedHappyPathTruncationAndSQLShape(t *testing.T) {
	t.Parallel()

	fdb := newFastPathFakeDB([][]any{
		{"repo-b", int64(42)},
		{"repo-a", int64(17)},
		{"repo-c", int64(3)},
	})
	fdb.queryCost = 171 * ms
	s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}

	page, err := s.SearchGrouped(context.Background(), "duckdb_100%", 2, 1)
	if err != nil {
		t.Fatalf("SearchGrouped() error = %v", err)
	}
	if !page.More || len(page.Groups) != 2 {
		t.Fatalf("page = %+v, want 2 trimmed groups with More=true", page)
	}
	if page.Groups[0].RepoID != "repo-b" || page.Groups[0].MatchCount != 42 {
		t.Fatalf("group[0] = %+v, want repo-b count 42", page.Groups[0])
	}
	if page.Groups[1].RepoID != "repo-a" || page.Groups[1].MatchCount != 17 {
		t.Fatalf("group[1] = %+v, want repo-a count 17", page.Groups[1])
	}
	if page.Partial != nil || page.DocumentsNotSearched != 0 {
		t.Fatalf("Partial=%+v DocumentsNotSearched=%d, want nil and 0", page.Partial, page.DocumentsNotSearched)
	}
	if !fdb.committed || fdb.indexOff {
		t.Fatalf("committed=%v indexOff=%v, want committed=true indexOff=false", fdb.committed, fdb.indexOff)
	}
	main := fdb.mainCall(t)
	if !main.execMode {
		t.Fatal("grouped query did not bind pgx.QueryExecModeExec")
	}
	if !strings.Contains(main.sql, "content_lower LIKE '%' || lower($1) || '%'") {
		t.Fatalf("grouped SQL must predicate content_lower LIKE: %s", main.sql)
	}
	if strings.Contains(main.sql, "lower(content)") {
		t.Fatalf("grouped SQL must never predicate lower(content): %s", main.sql)
	}
	if !strings.Contains(main.sql, "GROUP BY repo_id") || !strings.Contains(main.sql, "ORDER BY match_count DESC, repo_id ASC") {
		t.Fatalf("grouped SQL missing expected grouping/order: %s", main.sql)
	}
	if got := main.args[0].(string); got != `duckdb\_100\%` {
		t.Fatalf("escaped pattern arg = %q, want escaped LIKE literal", got)
	}
	if got := main.args[1].(int64); got != 3 {
		t.Fatalf("LIMIT arg = %d, want 3 (limit+1)", got)
	}
	if got := main.args[2].(int64); got != 1 {
		t.Fatalf("OFFSET arg = %d, want 1", got)
	}
	if fdb.timeoutSet != "2000ms" {
		t.Fatalf("statement_timeout = %q, want 2000ms", fdb.timeoutSet)
	}
}

func TestSearchGroupedTimeoutReturnsPartialWithUnknownNotSearched(t *testing.T) {
	t.Parallel()

	fdb := newFastPathFakeDB(nil)
	fdb.queryCost = 2150 * ms
	fdb.queryErr = &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}

	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	logs := &bytes.Buffer{}
	s := &unscoped.Searcher{
		Store:       fdb,
		Budget:      2000 * ms,
		Now:         fdb.clock.Now,
		Tracer:      provider.Tracer("test"),
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(logs, nil)),
	}

	page, err := s.SearchGrouped(context.Background(), "secret-trgm-pattern", 50, 0)
	if err != nil {
		t.Fatalf("SearchGrouped() error = %v", err)
	}
	if page.Groups == nil || len(page.Groups) != 0 || page.More {
		t.Fatalf("page = %+v, want empty non-nil Groups and More=false", page)
	}
	if page.DocumentsNotSearched != -1 {
		t.Fatalf("DocumentsNotSearched = %d, want -1", page.DocumentsNotSearched)
	}
	if page.Partial == nil || page.Partial.Progressed || !page.Partial.Cursor.IsZero() {
		t.Fatalf("Partial = %+v, want non-resumable Partial", page.Partial)
	}
	if page.Partial.Reason != querycontract.SearchPartialCandidateBudgetExceeded {
		t.Fatalf("Partial.Reason = %q, want %q", page.Partial.Reason, querycontract.SearchPartialCandidateBudgetExceeded)
	}
	if page.Partial.OverrunMS != 150 || page.Partial.BudgetMS != 2000 {
		t.Fatalf("Partial timing = %+v, want BudgetMS=2000 OverrunMS=150", page.Partial)
	}
	if fdb.aborted || fdb.indexOff {
		t.Fatalf("aborted=%v indexOff=%v after rollback to savepoint", fdb.aborted, fdb.indexOff)
	}
	attrs := spanAttrs(t, spans)
	if attrs["search.group_by"].AsString() != "repo_id" || attrs["search.outcome"].AsString() != "partial" {
		t.Fatalf("span attrs = %+v", attrs)
	}
	if strings.Contains(logs.String(), "secret-trgm-pattern") {
		t.Fatalf("partial log leaked pattern: %s", logs.String())
	}
	for _, wantAttr := range []string{`"operation":"search_file_content_grouped_any_repo"`, `"group_by":"repo_id"`} {
		if !strings.Contains(logs.String(), wantAttr) {
			t.Fatalf("partial log missing %s: %s", wantAttr, logs.String())
		}
	}
	counts, histograms, outcomes := collectMetrics(t, reader)
	if counts["eshu_dp_content_search_unscoped_total"] != 1 || outcomes["eshu_dp_content_search_unscoped_total"] != "partial" {
		t.Fatalf("metrics counts=%v outcomes=%v", counts, outcomes)
	}
	if counts["eshu_dp_content_search_no_progress_total"] != 1 || histograms["eshu_dp_content_search_unscoped_duration_seconds"] != 1 {
		t.Fatalf("expected no_progress and duration metrics, got counts=%v hist=%v", counts, histograms)
	}
}

func TestSearchGroupedRejectsNonTrigramAndPropagatesReadinessError(t *testing.T) {
	t.Parallel()

	fdb := newFastPathFakeDB(nil)
	s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}
	if _, err := s.SearchGrouped(context.Background(), "ab", 50, 0); err == nil {
		t.Fatal("SearchGrouped(ab) succeeded, want non-trigram error")
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("non-trigram SearchGrouped touched DB: %+v", fdb.calls)
	}

	fdb.readyErr = &pgconn.PgError{Code: "55000", Message: "trigram index building"}
	_, err := s.SearchGrouped(context.Background(), "terraform", 50, 0)
	if err == nil {
		t.Fatal("expected readiness error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
		t.Fatalf("err = %v, want wrapped 55000 PgError", err)
	}
}

func TestSearchUnorderedTrigramFastPathExactAndTruncated(t *testing.T) {
	t.Parallel()

	t.Run("exact under limit", func(t *testing.T) {
		t.Parallel()
		fdb := newFastPathFakeDB([][]any{
			{"repo-z", "z.tf", "sha1", "", "h1", int64(10), "hcl", "config"},
			{"repo-a", "a.tf", "sha2", "", "h2", int64(20), "hcl", "config"},
		})
		fdb.queryCost = 9 * ms
		s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}

		page, err := s.SearchUnordered(context.Background(), "terraform", 50)
		if err != nil {
			t.Fatalf("SearchUnordered() error = %v", err)
		}
		if page.More || page.Partial != nil || page.DocumentsNotSearched != 0 {
			t.Fatalf("page = %+v, want exact non-truncated page with 0 not searched", page)
		}
		if len(page.Files) != 2 || page.Files[0].RepoID != "repo-z" {
			t.Fatalf("Files = %+v, want returned rows preserved as scanned", page.Files)
		}
		main := fdb.mainCall(t)
		if strings.Contains(strings.ToUpper(main.sql), "ORDER BY") {
			t.Fatalf("unordered trigram SQL must not contain ORDER BY: %s", main.sql)
		}
		if !strings.Contains(main.sql, "content_lower LIKE '%' || lower($1) || '%'") {
			t.Fatalf("unordered SQL missing content_lower predicate: %s", main.sql)
		}
		if got := main.args[1].(int64); got != 51 {
			t.Fatalf("LIMIT arg = %d, want 51 (limit+1)", got)
		}
	})

	t.Run("limit+1 early stop marks documents_not_searched unknown", func(t *testing.T) {
		t.Parallel()
		fdb := newFastPathFakeDB([][]any{
			{"repo-1", "1.go", "s1", "", "h1", int64(5), "go", "source"},
			{"repo-2", "2.go", "s2", "", "h2", int64(5), "go", "source"},
			{"repo-3", "3.go", "s3", "", "h3", int64(5), "go", "source"},
		})
		fdb.queryCost = 5 * ms
		s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: quietLogger}

		page, err := s.SearchUnordered(context.Background(), "import", 2)
		if err != nil {
			t.Fatalf("SearchUnordered() error = %v", err)
		}
		if !page.More || len(page.Files) != 2 || page.Partial != nil || page.DocumentsNotSearched != -1 {
			t.Fatalf("page = %+v, want More=true 2 files Partial=nil DocumentsNotSearched=-1", page)
		}
	})

	t.Run("timeout returns non-resumable partial", func(t *testing.T) {
		t.Parallel()
		fdb := newFastPathFakeDB(nil)
		fdb.queryCost = 2100 * ms
		fdb.queryErr = &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		logs := &bytes.Buffer{}
		s := &unscoped.Searcher{Store: fdb, Budget: 2000 * ms, Now: fdb.clock.Now, Logger: slog.New(slog.NewJSONHandler(logs, nil))}

		page, err := s.SearchUnordered(context.Background(), "terraform", 50)
		if err != nil {
			t.Fatalf("SearchUnordered() error = %v", err)
		}
		if page.More || len(page.Files) != 0 || page.DocumentsNotSearched != -1 {
			t.Fatalf("page = %+v, want empty More=false DocumentsNotSearched=-1", page)
		}
		if page.Partial == nil || page.Partial.Progressed || !page.Partial.Cursor.IsZero() || page.Partial.Reason != querycontract.SearchPartialCandidateBudgetExceeded {
			t.Fatalf("Partial = %+v, want non-resumable candidate_budget_exceeded", page.Partial)
		}
		for _, wantAttr := range []string{`"operation":"search_file_content_unordered_any_repo"`, `"order":"unordered"`} {
			if !strings.Contains(logs.String(), wantAttr) {
				t.Fatalf("unordered partial log missing %s: %s", wantAttr, logs.String())
			}
		}
	})
}

func TestSearchUnorderedNonTrigramPartialPreservesScannedProgressAndCount(t *testing.T) {
	t.Parallel()

	corpus := newCorpus(1500, 500*time.Microsecond, func(i int) bool { return i == 10 })
	corpus.tailCost = func(int) time.Duration { return 3 * time.Second }
	clock := newFakeClock()
	fdb := newFakeDB(corpus, clock)
	searcher := &unscoped.Searcher{Store: fdb, Budget: 600 * ms, Now: clock.Now, Logger: quietLogger}

	page, err := searcher.SearchUnordered(context.Background(), "ab", 50)
	if err != nil {
		t.Fatalf("SearchUnordered(ab) error = %v", err)
	}
	if page.Partial == nil {
		t.Fatal("Partial = nil, want partial when non-trigram fallback exhausts budget")
	}
	if !page.Partial.Cursor.IsZero() {
		t.Fatalf("Partial.Cursor = %+v, want zero cursor for unordered", page.Partial.Cursor)
	}
	if !page.Partial.Progressed || page.Partial.RowsScannedInOrder == 0 || page.Partial.RowsMatched == 0 {
		t.Fatalf("Partial = %+v, must preserve Progressed=true and scanned/matched counts", page.Partial)
	}
	if page.DocumentsNotSearched <= 0 {
		t.Fatalf("DocumentsNotSearched = %d, want positive measured count preserved from ordered fallback", page.DocumentsNotSearched)
	}
	if strings.Contains(page.Partial.Hint, "scanned no rows") {
		t.Fatalf("Partial.Hint = %q, must not falsely claim scanned no rows when rows were scanned", page.Partial.Hint)
	}
}

func TestRunFastPathClampsSubMillisecondBudgetToOneMillisecond(t *testing.T) {
	t.Parallel()

	fdb := newFastPathFakeDB(nil)
	s := &unscoped.Searcher{Store: fdb, Budget: 100 * time.Microsecond, Now: fdb.clock.Now, Logger: quietLogger}

	if _, err := s.SearchGrouped(context.Background(), "terraform", 50, 0); err != nil {
		t.Fatalf("SearchGrouped() error = %v", err)
	}
	if fdb.timeoutSet != "1ms" {
		t.Fatalf("statement_timeout = %q, want 1ms (never 0ms)", fdb.timeoutSet)
	}
}

func TestSearchUnorderedNonTrigramFallsBackSafelyToOrderedWalk(t *testing.T) {
	t.Parallel()

	corpus := newCorpus(300, 50*time.Microsecond, func(i int) bool { return i == 250 })
	clock := newFakeClock()
	fdb := newFakeDB(corpus, clock)
	searcher := &unscoped.Searcher{Store: fdb, Budget: unscoped.DefaultBudget, Now: clock.Now, Logger: quietLogger}

	page, err := searcher.SearchUnordered(context.Background(), "ab", 50)
	if err != nil {
		t.Fatalf("SearchUnordered(ab) error = %v", err)
	}
	if len(page.Files) != 1 || page.More || page.Partial != nil || page.DocumentsNotSearched != 0 {
		t.Fatalf("page = %+v, want exact 1-match ordered fallback", page)
	}
	if ranTail, _ := tailPhases(fdb.tx); ranTail {
		t.Fatal("non-trigram SearchUnordered must not run trigram tail / unindexed seq scan")
	}
}

func TestFastPathSQLStatementsUseContentLower(t *testing.T) {
	t.Parallel()
	stmts := unscoped.FastPathStatements()
	for name, sqlText := range map[string]string{
		"GroupedFirst":   stmts.GroupedFirst,
		"UnorderedFirst": stmts.UnorderedFirst,
	} {
		if !strings.Contains(sqlText, "content_lower LIKE '%' || lower($1) || '%'") {
			t.Errorf("%s missing content_lower LIKE predicate: %s", name, sqlText)
		}
		if strings.Contains(sqlText, "lower(content)") {
			t.Errorf("%s contains forbidden lower(content): %s", name, sqlText)
		}
	}
	if strings.Contains(strings.ToUpper(stmts.UnorderedFirst), "ORDER BY") {
		t.Errorf("UnorderedFirst must not contain ORDER BY: %s", stmts.UnorderedFirst)
	}
	_ = fmt.Sprint(stmts)
}
