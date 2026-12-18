// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// unscopedSnapshotStore is a guarded read store whose snapshot answers the
// unscoped search statements from a script. The walk's behavior is proved in
// the unscoped package; these tests prove the reader wires to it.
type unscopedSnapshotStore struct {
	db.ReadStore
	tx *unscopedSnapshotTx
}

func (s *unscopedSnapshotStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return s.tx, nil
}

func (s *unscopedSnapshotStore) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return nil, fmt.Errorf("unbounded read store query reached: %s", query)
}

type unscopedSnapshotTx struct {
	readyErr error
	// lowerReadyErr fails only the lowercase-index readiness check, so the
	// test proves the second 503 path maps to the sentinel (#7975).
	lowerReadyErr error
	hitKeys       []string
	log           []string
	args          [][]any
	// cancelSteps makes every window statement fail with a server cancel, so
	// the walk can only end in a partial result.
	cancelSteps bool
	groupRows   [][]any
}

func (tx *unscopedSnapshotTx) Commit() error   { return nil }
func (tx *unscopedSnapshotTx) Rollback() error { return nil }
func (tx *unscopedSnapshotTx) QueryRowContext(_ context.Context, query string, _ ...any) db.Row {
	return &scriptedRow{query: query}
}

// scriptedRow answers single-row reads: set_config reports the applied value;
// anything else scans zero values.
type scriptedRow struct {
	query string
}

func (r *scriptedRow) Scan(dest ...any) error {
	for _, d := range dest {
		if s, ok := d.(*string); ok {
			*s = "1000ms"
		}
	}
	return nil
}

func (tx *unscopedSnapshotTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q := strings.TrimSpace(query)
	tx.log = append(tx.log, strings.SplitN(q, "\n", 2)[0])
	tx.args = append(tx.args, args)
	switch {
	case strings.Contains(q, "content_hash) IN ("):
		// Shape-B snippet re-read: the scripted store proves the reader
		// wiring, not SQL, so enrichment degrades to omission here; the
		// live tests prove the statement itself.
		return &scriptedRows{pos: -1}, nil
	case strings.Contains(q, "eshu_require_content_substring_indexes_ready"):
		if tx.readyErr != nil {
			return nil, tx.readyErr
		}
		return &scriptedRows{pos: -1}, nil
	case strings.Contains(q, "eshu_require_content_lower_trgm_index_ready"):
		if tx.lowerReadyErr != nil {
			return nil, tx.lowerReadyErr
		}
		return &scriptedRows{pos: -1}, nil
	case strings.Contains(q, "FROM content_files"):
		if tx.cancelSteps {
			return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		}
		if strings.Contains(q, "GROUP BY repo_id") {
			return &scriptedRows{pos: -1, data: tx.groupRows}, nil
		}
		rows := &scriptedRows{pos: -1}
		unordered := !strings.Contains(strings.ToUpper(q), "ORDER BY")
		for _, key := range tx.hitKeys {
			if unordered {
				rows.data = append(rows.data, []any{"repo-1", key, "sha", "", "hash", int64(3), "go", "source"})
				continue
			}
			rows.data = append(rows.data, []any{"hit", "repo-1", key, "sha", "", "hash", int64(3), "go", "source"})
		}
		return rows, nil
	}
	return &scriptedRows{pos: -1}, nil
}

type scriptedRows struct {
	data [][]any
	pos  int
}

func (r *scriptedRows) Next() bool   { r.pos++; return r.pos < len(r.data) }
func (r *scriptedRows) Err() error   { return nil }
func (r *scriptedRows) Close() error { return nil }
func (r *scriptedRows) Scan(dest ...any) error {
	for i, d := range dest {
		switch ptr := d.(type) {
		case *string:
			*ptr = r.data[r.pos][i].(string)
		case *int:
			*ptr = int(r.data[r.pos][i].(int64))
		case *int64:
			*ptr = r.data[r.pos][i].(int64)
		case *bool:
			*ptr = r.data[r.pos][i].(bool)
		}
	}
	return nil
}

func TestContentReaderSearchFilesUnscopedUsesBoundedSnapshot(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{hitKeys: []string{"a.go", "b.go"}}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx})

	page, err := reader.SearchFilesUnscoped(context.Background(), "render", 5, 0, "", "", 0, "", "")
	if err != nil {
		t.Fatalf("SearchFilesUnscoped() error = %v", err)
	}
	if len(page.Files) != 2 || page.More || page.Partial != nil {
		t.Fatalf("page = %+v, want two exact rows", page)
	}
	if !strings.Contains(tx.log[0], "eshu_require_content_substring_indexes_ready") {
		t.Fatalf("first statement = %q, want the readiness check", tx.log[0])
	}
}

func TestContentReaderSearchFilesUnscopedBudgetIsPerCall(t *testing.T) {
	t.Parallel()
	tx := &unscopedSnapshotTx{cancelSteps: true}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx}).WithUnscopedSearch(200*time.Millisecond, nil)
	for _, tc := range []struct{ requested, want int }{{100, 100}, {0, 200}} {
		page, err := reader.SearchFilesUnscoped(context.Background(), "render", 5, 0, "", "", tc.requested, "", "")
		if err != nil || page.Partial == nil {
			t.Fatalf("budget %d: page = %+v, error = %v; want partial", tc.requested, page, err)
		}
		if got := page.Partial.BudgetMS; got != int64(tc.want) {
			t.Fatalf("budget %d: partial budget = %d, want %d", tc.requested, got, tc.want)
		}
	}
}

func TestContentReaderSearchFilesUnscopedClassifiesReadinessFailure(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{readyErr: &pgconn.PgError{Code: "55000", Message: "content substring indexes are not ready"}}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx})

	_, err := reader.SearchFilesUnscoped(context.Background(), "render", 5, 0, "", "", 0, "", "")
	if !errors.Is(err, ErrContentSubstringIndexesNotReady) {
		t.Fatalf("SearchFilesUnscoped() error = %v, want the readiness sentinel", err)
	}
}

func TestContentReaderSearchFilesUnscopedClassifiesLowercaseReadinessFailure(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{lowerReadyErr: &pgconn.PgError{Code: "55000", Message: "content substring indexes are not ready"}}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx})

	_, err := reader.SearchFilesUnscoped(context.Background(), "render", 5, 0, "", "", 0, "", "")
	if !errors.Is(err, ErrContentSubstringIndexesNotReady) {
		t.Fatalf("SearchFilesUnscoped() error = %v, want the readiness sentinel", err)
	}
}

// The paged seam's no-scope branch used to run the unbounded statement. It now
// goes through the same bounded walk, and a page the budget cut short is an
// error there rather than rows that look complete.
func TestContentReaderSearchFilesWithoutScopeIsBounded(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{hitKeys: []string{"a.go"}}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx})
	rows, err := reader.SearchFiles(context.Background(), "", nil, "render", 5, 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("SearchFiles() = (%v, %v), want one row from the bounded walk", rows, err)
	}

	cut := &unscopedSnapshotTx{cancelSteps: true}
	reader = NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: cut}).WithUnscopedSearch(100*time.Millisecond, nil)
	if _, err := reader.SearchFiles(context.Background(), "", nil, "render", 5, 0); !errors.Is(err, ErrUnscopedSearchPartial) {
		t.Fatalf("SearchFiles() error = %v, want ErrUnscopedSearchPartial", err)
	}
}

// TestContentHandlerUnscopedSearchEndToEndPartial drives the real handler over
// the real reader and bounded walk: when every window and the tail are
// cancelled by the server, the caller gets HTTP 200, truncated, and a partial
// truth level with a reason, not an error and not an empty complete page.
func TestContentHandlerUnscopedSearchEndToEndPartial(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{cancelSteps: true}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx}).WithUnscopedSearch(100*time.Millisecond, nil)
	handler := &ContentHandler{Content: reader, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(`{"query":"render"}`))
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Truncated bool `json:"truncated"`
			Partial   *struct {
				Reason string `json:"reason"`
			} `json:"partial"`
		} `json:"data"`
		Truth struct {
			Level string `json:"level"`
		} `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !env.Data.Truncated || env.Data.Partial == nil || env.Truth.Level != "partial" {
		t.Fatalf("envelope = %s, want truncated, partial, truth level partial", rec.Body.String())
	}
}

type groupedEnrichStore struct {
	unscopedSnapshotStore
	scopeQueries []string
	scopeRows    [][]any
	scopeErr     error
}

func (s *groupedEnrichStore) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	s.scopeQueries = append(s.scopeQueries, query)
	if s.scopeErr != nil {
		return nil, s.scopeErr
	}
	return &scriptedRows{pos: -1, data: s.scopeRows}, nil
}

func TestContentReaderSearchFilesGroupedEnrichesRepoNameFromIngestionScopes(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{
		groupRows: [][]any{
			{"repo-1", int64(9)},
			{"repo-2", int64(4)},
		},
	}
	store := &groupedEnrichStore{
		unscopedSnapshotStore: unscopedSnapshotStore{tx: tx},
		scopeRows: [][]any{
			{"repo-1", "eshu", "", "", "", "eshu-hq/eshu", false, "repo-1"},
		},
	}
	reader := NewContentReaderWithReadStore(store)

	page, err := reader.SearchFilesGrouped(context.Background(), nil, "terraform", 50, 0, 0, false, "", "")
	if err != nil {
		t.Fatalf("SearchFilesGrouped() error = %v", err)
	}
	if len(page.Groups) != 2 || page.Groups[0].RepoName != "eshu" || page.Groups[1].RepoName != "" {
		t.Fatalf("groups = %+v, want repo-1 enriched with repo_name=eshu and uncatalogued repo-2 omitted", page.Groups)
	}
	if len(store.scopeQueries) != 1 || !strings.Contains(store.scopeQueries[0], "ingestion_scopes") || strings.Contains(store.scopeQueries[0], "FROM repositories") {
		t.Fatalf("repo_name lookup queries = %v, must query ingestion_scopes and never repositories", store.scopeQueries)
	}
}

func TestContentReaderSearchFilesGroupedDegradesWithTelemetryOnRepoNameEnrichError(t *testing.T) {
	t.Parallel()

	const secretSentinel = "S3cr3t-Catalog-Driver-Error-12314"

	cases := []struct {
		name      string
		err       error
		wantClass string
	}{
		{
			name:      "deadline exceeded",
			err:       fmt.Errorf("catalog query %s: %w", secretSentinel, context.DeadlineExceeded),
			wantClass: "deadline",
		},
		{
			name:      "context canceled",
			err:       fmt.Errorf("catalog query %s: %w", secretSentinel, context.Canceled),
			wantClass: "canceled",
		},
		{
			name:      "generic catalog read error",
			err:       fmt.Errorf("pgx driver failure: %s", secretSentinel),
			wantClass: "catalog_read_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))

			tx := &unscopedSnapshotTx{
				groupRows: [][]any{
					{"repo-1", int64(9)},
					{"repo-2", int64(4)},
				},
			}
			store := &groupedEnrichStore{
				unscopedSnapshotStore: unscopedSnapshotStore{tx: tx},
				scopeErr:              tc.err,
			}
			reader := NewContentReaderWithReadStore(store).WithUnscopedSearch(0, logger)

			ctx, parentSpan := tp.Tracer("grouped-enrich-test").Start(context.Background(), "test.grouped_search")
			page, err := reader.SearchFilesGrouped(ctx, nil, "terraform", 50, 0, 0, false, "", "")
			parentSpan.End()

			if err != nil {
				t.Fatalf("SearchFilesGrouped() must degrade best-effort, got error = %v", err)
			}
			if len(page.Groups) != 2 || page.Groups[0].RepoID != "repo-1" || page.Groups[0].MatchCount != 9 || page.Groups[0].RepoName != "" || page.Groups[1].RepoID != "repo-2" || page.Groups[1].RepoName != "" {
				t.Fatalf("groups = %+v, want both buckets preserved with empty repo_name", page.Groups)
			}

			var parentEnded *tracetest.SpanStub
			spans := exporter.GetSpans()
			for i := range spans {
				if spans[i].Name == "test.grouped_search" {
					parentEnded = &spans[i]
					break
				}
			}
			if parentEnded == nil {
				t.Fatalf("parent span test.grouped_search not recorded in %d spans", len(spans))
			}
			if strings.Contains(parentEnded.Status.Description, secretSentinel) {
				t.Fatalf("span status description leaked raw error: %q", parentEnded.Status.Description)
			}

			spanAttrs := make(map[string]any, len(parentEnded.Attributes))
			for _, kv := range parentEnded.Attributes {
				key := string(kv.Key)
				valStr := kv.Value.String()
				if strings.Contains(key, secretSentinel) || strings.Contains(valStr, secretSentinel) {
					t.Fatalf("span attribute %q leaked raw error: %q", key, valStr)
				}
				spanAttrs[key] = kv.Value.AsInterface()
			}
			if degraded, ok := spanAttrs["eshu.content_search.repo_name_enrich_degraded"].(bool); !ok || !degraded {
				t.Errorf("span attribute eshu.content_search.repo_name_enrich_degraded = %#v, want true", spanAttrs["eshu.content_search.repo_name_enrich_degraded"])
			}
			if gotClass, ok := spanAttrs["eshu.content_search.repo_name_enrich_error_class"].(string); !ok || gotClass != tc.wantClass {
				t.Errorf("span attribute eshu.content_search.repo_name_enrich_error_class = %#v, want %q", spanAttrs["eshu.content_search.repo_name_enrich_error_class"], tc.wantClass)
			}

			var foundEvent bool
			for _, ev := range parentEnded.Events {
				if strings.Contains(ev.Name, secretSentinel) {
					t.Fatalf("span event name leaked raw error: %q", ev.Name)
				}
				if ev.Name != "query.content_search.repo_name_enrich_degraded" {
					continue
				}
				foundEvent = true
				evAttrs := make(map[string]any, len(ev.Attributes))
				for _, kv := range ev.Attributes {
					if strings.Contains(kv.Value.String(), secretSentinel) {
						t.Fatalf("span event attribute %q leaked raw error: %q", kv.Key, kv.Value.String())
					}
					evAttrs[string(kv.Key)] = kv.Value.AsInterface()
				}
				if got := evAttrs["error_class"]; got != tc.wantClass {
					t.Errorf("event error_class = %#v, want %q", got, tc.wantClass)
				}
				if got := evAttrs["group_count"]; got != int64(2) {
					t.Errorf("event group_count = %#v, want 2", got)
				}
				if got := evAttrs["repo_id_count"]; got != int64(2) {
					t.Errorf("event repo_id_count = %#v, want 2", got)
				}
			}
			if !foundEvent {
				t.Errorf("parent span missing query.content_search.repo_name_enrich_degraded event")
			}

			rawLog := strings.TrimSpace(logs.String())
			if rawLog == "" {
				t.Fatalf("expected structured warning log on repo_name enrichment error, got empty log")
			}
			if strings.Contains(rawLog, secretSentinel) {
				t.Fatalf("warning log leaked raw driver error: %s", rawLog)
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(rawLog), &record); err != nil {
				t.Fatalf("decode warning log %q: %v", rawLog, err)
			}
			if record["level"] != "WARN" {
				t.Errorf("log level = %v, want WARN (log: %s)", record["level"], rawLog)
			}
			if record["error_class"] != tc.wantClass {
				t.Errorf("log error_class = %v, want %q (log: %s)", record["error_class"], tc.wantClass, rawLog)
			}
			if _, hasRawErr := record["error"]; hasRawErr {
				t.Errorf("log must not carry raw error field: %s", rawLog)
			}
		})
	}
}

func TestContentReaderSearchFilesUnorderedWiresToFastPath(t *testing.T) {
	t.Parallel()

	tx := &unscopedSnapshotTx{hitKeys: []string{"z.go", "a.go"}}
	reader := NewContentReaderWithReadStore(&unscopedSnapshotStore{tx: tx})
	page, err := reader.SearchFilesUnordered(context.Background(), "terraform", 50, 0, false, "", "")
	if err != nil {
		t.Fatalf("SearchFilesUnordered() error = %v", err)
	}
	if len(page.Files) != 2 || page.DocumentsNotSearched != 0 || page.Partial != nil {
		t.Fatalf("page = %+v, want 2 rows with 0 not searched", page)
	}
	for _, stmt := range tx.log {
		if strings.Contains(strings.ToUpper(stmt), "ORDER BY") && strings.Contains(stmt, "FROM content_files") {
			t.Fatalf("unordered fast path issued ORDER BY: %v", tx.log)
		}
	}
}

type singleScopedDispatchRecordingDB struct {
	unscopedSnapshotStore
	queries []string
}

func (s *singleScopedDispatchRecordingDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	s.queries = append(s.queries, query)
	return &scriptedRows{pos: -1}, nil
}

func TestContentReaderSearchFilesAndEntitiesSingleElementRepoIDsStayScoped(t *testing.T) {
	t.Parallel()

	t.Run("SearchFiles routes repoID==empty len(repoIDs)==1 to scoped query", func(t *testing.T) {
		t.Parallel()
		tx := &unscopedSnapshotTx{hitKeys: []string{"leak.go"}}
		store := &singleScopedDispatchRecordingDB{unscopedSnapshotStore: unscopedSnapshotStore{tx: tx}}
		reader := NewContentReaderWithReadStore(store)

		_, err := reader.SearchFiles(context.Background(), "", []string{"repo-a"}, "render", 10, 0)
		if err != nil {
			t.Fatalf("SearchFiles() error = %v", err)
		}
		if len(tx.log) != 0 {
			t.Fatalf("single-element repoIDs fell through to unscoped snapshot walk: %v", tx.log)
		}
		if len(store.queries) != 1 || !strings.Contains(store.queries[0], "repo_id = $1") {
			t.Fatalf("queries = %v, want single-repo scoped query", store.queries)
		}
	})

	t.Run("SearchEntities routes repoID==empty len(repoIDs)==1 to scoped query", func(t *testing.T) {
		t.Parallel()
		tx := &unscopedSnapshotTx{hitKeys: []string{"leak.go"}}
		store := &singleScopedDispatchRecordingDB{unscopedSnapshotStore: unscopedSnapshotStore{tx: tx}}
		reader := NewContentReaderWithReadStore(store)

		_, err := reader.SearchEntities(context.Background(), "", []string{"repo-a"}, "render", 10, 0)
		if err != nil {
			t.Fatalf("SearchEntities() error = %v", err)
		}
		if len(tx.log) != 0 {
			t.Fatalf("single-element repoIDs fell through to unscoped snapshot walk: %v", tx.log)
		}
		if len(store.queries) != 1 || !strings.Contains(store.queries[0], "repo_id = $1") {
			t.Fatalf("queries = %v, want single-repo scoped query", store.queries)
		}
	})
}
