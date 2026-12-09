// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/jackc/pgx/v5/pgconn"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestContentReaderRepositoryCoverageDerivesEntityTotalsFromOnePass pins the
// #7126 single-pass shape: one grouped content_entities statement yields the
// type counts, and the total and newest indexed_at are derived from its rows
// instead of two more whole-repository scans. It lives in package query (not
// internal/query/repository) because it drives the root ContentReader through
// the recording-DB rig, which repository/ tests cannot reach without an import
// cycle. The rig serves results strictly in order, so any extra content_entities
// statement would consume the wrong result and fail the assertions.
func TestContentReaderRepositoryCoverageDerivesEntityTotalsFromOnePass(t *testing.T) {
	t.Parallel()

	fileIndexedAt := time.Date(2026, 5, 29, 11, 58, 0, 0, time.UTC)
	older := time.Date(2026, 5, 29, 12, 0, 0, 0, time.UTC)
	newest := time.Date(2026, 5, 29, 12, 5, 0, 0, time.UTC)
	db := openContentReaderTestDB(t, repositoryCoverageResults(fileIndexedAt, [][]driver.Value{
		{"Function", int64(5), older},
		{"TerraformResource", int64(2), newest},
	}))

	coverage, err := NewContentReader(db).RepositoryCoverage(t.Context(), "repo-1")
	if err != nil {
		t.Fatalf("RepositoryCoverage() error = %v, want nil", err)
	}
	if got, want := coverage.EntityTypes, []querycontract.RepositoryEntityTypeCount{
		{EntityType: "Function", Count: 5},
		{EntityType: "TerraformResource", Count: 2},
	}; !repositoryEntityTypeCountsEqual(got, want) {
		t.Fatalf("EntityTypes = %#v, want %#v", got, want)
	}
	if got, want := coverage.EntityCount, 7; got != want {
		t.Fatalf("EntityCount = %d, want %d (sum of type counts)", got, want)
	}
	if !coverage.EntityIndexedAt.Equal(newest) || coverage.EntityIndexedAt.Location() != time.UTC {
		t.Fatalf("EntityIndexedAt = %v, want newest group max %v in UTC", coverage.EntityIndexedAt, newest)
	}
	if coverage.FileCount != 42 || !coverage.FileIndexedAt.Equal(fileIndexedAt) {
		t.Fatalf("file coverage = %d @ %v, want 42 @ %v", coverage.FileCount, coverage.FileIndexedAt, fileIndexedAt)
	}
}

// TestContentReaderRepositoryCoverageEmptyAndNullEntityRows preserves the
// pre-#7126 values for a repository with no entities and for groups whose
// indexed_at is NULL: a zero count, a zero time, and a non-nil empty slice; a
// NULL group max never masks a real one.
func TestContentReaderRepositoryCoverageEmptyAndNullEntityRows(t *testing.T) {
	t.Parallel()

	fileIndexedAt := time.Date(2026, 5, 29, 11, 58, 0, 0, time.UTC)
	real := time.Date(2026, 5, 29, 12, 0, 0, 0, time.UTC)

	empty, err := NewContentReader(openContentReaderTestDB(t, repositoryCoverageResults(fileIndexedAt, nil))).
		RepositoryCoverage(t.Context(), "repo-empty")
	if err != nil {
		t.Fatalf("RepositoryCoverage(empty) error = %v", err)
	}
	if empty.EntityCount != 0 || !empty.EntityIndexedAt.IsZero() || empty.EntityTypes == nil || len(empty.EntityTypes) != 0 {
		t.Fatalf("empty coverage = %d %v %#v, want 0, zero time, non-nil empty slice",
			empty.EntityCount, empty.EntityIndexedAt, empty.EntityTypes)
	}

	nullOnly, err := NewContentReader(openContentReaderTestDB(t, repositoryCoverageResults(fileIndexedAt, [][]driver.Value{
		{"Function", int64(3), nil},
	}))).RepositoryCoverage(t.Context(), "repo-null")
	if err != nil {
		t.Fatalf("RepositoryCoverage(null) error = %v", err)
	}
	if nullOnly.EntityCount != 3 || !nullOnly.EntityIndexedAt.IsZero() {
		t.Fatalf("null-only coverage = %d %v, want 3 with zero time", nullOnly.EntityCount, nullOnly.EntityIndexedAt)
	}

	mixed, err := NewContentReader(openContentReaderTestDB(t, repositoryCoverageResults(fileIndexedAt, [][]driver.Value{
		{"Function", int64(3), nil},
		{"Module", int64(1), real},
	}))).RepositoryCoverage(t.Context(), "repo-mixed")
	if err != nil {
		t.Fatalf("RepositoryCoverage(mixed) error = %v", err)
	}
	if !mixed.EntityIndexedAt.Equal(real) {
		t.Fatalf("mixed EntityIndexedAt = %v, want %v (NULL group max must not mask a real one)", mixed.EntityIndexedAt, real)
	}
}

// repositoryCoverageResults queues the fallback statements RepositoryCoverage
// issues on a rollup miss, in order: empty rollup summary lookup, collapsed
// single content_files grouped pass, and the single grouped content_entities
// pass answered with entityRows.
func repositoryCoverageResults(fileIndexedAt time.Time, entityRows [][]driver.Value) []contentReaderQueryResult {
	return []contentReaderQueryResult{
		{
			columns:       []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
			rows:          nil,
			queryContains: []string{"FROM repository_content_coverage_summaries", "WHERE repo_id = $1"},
		},
		{
			columns: []string{"language", "file_count", "indexed_at"},
			rows: [][]driver.Value{
				{"go", int64(30), fileIndexedAt},
				{"yaml", int64(12), fileIndexedAt.Add(-time.Minute)},
			},
			queryContains: []string{"FROM content_files", "max(indexed_at)", "GROUP BY"},
		},
		{
			columns: []string{"entity_type", "entity_count", "indexed_at"},
			rows:    entityRows,
			queryContains: []string{
				"count(*)", "max(indexed_at)", "FROM content_entities", "GROUP BY entity_type",
				"ORDER BY entity_count DESC, entity_type",
			},
		},
	}
}

func repositoryEntityTypeCountsEqual(got, want []querycontract.RepositoryEntityTypeCount) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestContentReaderRepositoryCoverageReadsPrecomputedRollupSummary pins #12420:
// when repository_content_coverage_summaries holds a pre-computed row,
// RepositoryCoverage serves it in one O(1) primary-key lookup without touching
// content_files or content_entities.
func TestContentReaderRepositoryCoverageReadsPrecomputedRollupSummary(t *testing.T) {
	t.Parallel()

	fileIndexedAt := time.Date(2026, 5, 29, 11, 58, 0, 0, time.UTC)
	entityIndexedAt := time.Date(2026, 5, 29, 12, 5, 0, 0, time.UTC)
	db := openContentReaderTestDB(t, []contentReaderQueryResult{
		{
			columns: []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
			rows: [][]driver.Value{{
				int64(42000),
				int64(310000),
				fileIndexedAt,
				entityIndexedAt,
				[]byte(`[{"language":"go","file_count":30000},{"language":"yaml","file_count":12000}]`),
				[]byte(`[{"entity_type":"Function","count":250000},{"entity_type":"Struct","count":60000}]`),
			}},
			queryContains: []string{"FROM repository_content_coverage_summaries", "WHERE repo_id = $1"},
		},
	})

	coverage, err := NewContentReader(db).RepositoryCoverage(t.Context(), "repo-large")
	if err != nil {
		t.Fatalf("RepositoryCoverage() error = %v, want nil", err)
	}
	if !coverage.Available || coverage.FileCount != 42000 || coverage.EntityCount != 310000 {
		t.Fatalf("coverage = %+v, want Available=true FileCount=42000 EntityCount=310000", coverage)
	}
	if !coverage.FileIndexedAt.Equal(fileIndexedAt) || !coverage.EntityIndexedAt.Equal(entityIndexedAt) {
		t.Fatalf("timestamps = (%v, %v), want (%v, %v)", coverage.FileIndexedAt, coverage.EntityIndexedAt, fileIndexedAt, entityIndexedAt)
	}
	if len(coverage.Languages) != 2 || coverage.Languages[0].Language != "go" || coverage.Languages[0].FileCount != 30000 {
		t.Fatalf("Languages = %#v, want [{go 30000} {yaml 12000}]", coverage.Languages)
	}
	if len(coverage.EntityTypes) != 2 || coverage.EntityTypes[0].EntityType != "Function" || coverage.EntityTypes[0].Count != 250000 {
		t.Fatalf("EntityTypes = %#v, want [{Function 250000} {Struct 60000}]", coverage.EntityTypes)
	}
}

type fakeCoverageSummaryExecer struct {
	queries []string
	args    [][]any
	err     error
}

func (f *fakeCoverageSummaryExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, append([]any(nil), args...))
	if f.err != nil {
		return nil, f.err
	}
	return driver.RowsAffected(1), nil
}

// TestContentReaderRepositoryCoverageFallbackWriteThroughAndReadOnlySafety pins
// #12420's fallback path: on a rollup miss, RepositoryCoverage collapses
// content_files into one grouped pass, queries content_entities in one grouped
// pass, and best-effort inserts the summary with ON CONFLICT DO NOTHING when a
// writer is attached — never overwriting an authoritative ContentWriter row,
// ignoring write errors (e.g. standby/read-only replicas), and recording a
// diagnostic span event/attribute on failure.
func TestContentReaderRepositoryCoverageFallbackWriteThroughAndReadOnlySafety(t *testing.T) {
	t.Parallel()

	fileIndexedAt := time.Date(2026, 5, 29, 11, 58, 0, 0, time.UTC)
	entityIndexedAt := time.Date(2026, 5, 29, 12, 5, 0, 0, time.UTC)

	for _, tc := range []struct {
		name         string
		writeErr     error
		wantFailed   bool
		wantSQLState string
	}{
		{name: "writes through on primary", writeErr: nil},
		{
			name:         "ignores read-only replica error and records span telemetry",
			writeErr:     &pgconn.PgError{Code: "25006", Message: "cannot execute INSERT in a read-only transaction"},
			wantFailed:   true,
			wantSQLState: "25006",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := openContentReaderTestDB(t, []contentReaderQueryResult{
				{
					columns:       []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
					rows:          nil, // rollup miss
					queryContains: []string{"FROM repository_content_coverage_summaries", "WHERE repo_id = $1"},
				},
				{
					columns: []string{"language", "file_count", "indexed_at"},
					rows: [][]driver.Value{
						{"go", int64(30), fileIndexedAt},
						{"yaml", int64(12), fileIndexedAt.Add(-time.Minute)},
					},
					queryContains: []string{"FROM content_files", "max(indexed_at)", "GROUP BY"},
				},
				{
					columns: []string{"entity_type", "entity_count", "indexed_at"},
					rows: [][]driver.Value{
						{"Function", int64(5), entityIndexedAt},
					},
					queryContains: []string{"FROM content_entities", "GROUP BY entity_type"},
				},
			})
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

			writer := &fakeCoverageSummaryExecer{err: tc.writeErr}
			reader := NewContentReader(db).WithCoverageSummaryWriter(writer)
			reader.tracer = provider.Tracer("test")

			coverage, err := reader.RepositoryCoverage(t.Context(), "repo-cold")
			if err != nil {
				t.Fatalf("RepositoryCoverage() error = %v, want nil", err)
			}
			if coverage.FileCount != 42 || coverage.EntityCount != 5 || !coverage.FileIndexedAt.Equal(fileIndexedAt) {
				t.Fatalf("coverage = %+v, want FileCount=42 EntityCount=5 FileIndexedAt=%v", coverage, fileIndexedAt)
			}
			if len(writer.queries) != 1 || !strings.Contains(writer.queries[0], "INSERT INTO repository_content_coverage_summaries") {
				t.Fatalf("write-through queries = %v, want 1 insert into repository_content_coverage_summaries", writer.queries)
			}
			if !strings.Contains(writer.queries[0], "ON CONFLICT (repo_id) DO NOTHING") {
				t.Fatalf("write-through query must use ON CONFLICT (repo_id) DO NOTHING so cold reads never overwrite ContentWriter rows:\n%s", writer.queries[0])
			}
			if strings.Contains(writer.queries[0], "DO UPDATE") {
				t.Fatalf("write-through query must not use DO UPDATE:\n%s", writer.queries[0])
			}

			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			var gotFailed bool
			var gotSQLState string
			for _, attr := range ended[0].Attributes() {
				if string(attr.Key) == "eshu.repository_coverage.write_through_failed" {
					gotFailed = attr.Value.AsBool()
				}
				if string(attr.Key) == "db.postgresql.sqlstate" {
					gotSQLState = attr.Value.AsString()
				}
			}
			if gotFailed != tc.wantFailed {
				t.Fatalf("eshu.repository_coverage.write_through_failed = %v, want %v", gotFailed, tc.wantFailed)
			}
			if gotSQLState != tc.wantSQLState {
				t.Fatalf("db.postgresql.sqlstate = %q, want %q", gotSQLState, tc.wantSQLState)
			}
			var sawFailedEvent bool
			for _, ev := range ended[0].Events() {
				if ev.Name == "repository_coverage_write_through_failed" {
					sawFailedEvent = true
				}
			}
			if sawFailedEvent != tc.wantFailed {
				t.Fatalf("saw repository_coverage_write_through_failed event = %v, want %v", sawFailedEvent, tc.wantFailed)
			}
		})
	}
}

// TestContentReaderRepositoryCoverageSkipsWriteThroughForZeroCountRepos pins
// #12420: nonexistent, unindexed, or retired repositories with 0 files and 0
// entities must not insert zombie zero-count rows into
// repository_content_coverage_summaries on cold reads.
func TestContentReaderRepositoryCoverageSkipsWriteThroughForZeroCountRepos(t *testing.T) {
	t.Parallel()

	db := openContentReaderTestDB(t, []contentReaderQueryResult{
		{
			columns:       []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
			rows:          nil,
			queryContains: []string{"FROM repository_content_coverage_summaries", "WHERE repo_id = $1"},
		},
		{
			columns:       []string{"language", "file_count", "indexed_at"},
			rows:          nil,
			queryContains: []string{"FROM content_files", "max(indexed_at)", "GROUP BY"},
		},
		{
			columns:       []string{"entity_type", "entity_count", "indexed_at"},
			rows:          nil,
			queryContains: []string{"FROM content_entities", "GROUP BY entity_type"},
		},
	})
	writer := &fakeCoverageSummaryExecer{}
	reader := NewContentReader(db).WithCoverageSummaryWriter(writer)

	coverage, err := reader.RepositoryCoverage(t.Context(), "repo-nonexistent")
	if err != nil {
		t.Fatalf("RepositoryCoverage() error = %v, want nil", err)
	}
	if !coverage.Available || coverage.FileCount != 0 || coverage.EntityCount != 0 {
		t.Fatalf("coverage = %+v, want Available=true FileCount=0 EntityCount=0", coverage)
	}
	if len(writer.queries) != 0 {
		t.Fatalf("write-through queries = %d, want 0 for zero-count repo", len(writer.queries))
	}
}
