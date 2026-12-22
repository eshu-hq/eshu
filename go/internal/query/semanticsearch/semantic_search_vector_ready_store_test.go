// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semanticsearch

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingSearchVectorReadyQueryer struct {
	lastQuery string
	lastArgs  []any
	err       error
}

func (q *recordingSearchVectorReadyQueryer) QueryContext(_ context.Context, query string, args ...any) (*sql.Rows, error) {
	q.lastQuery = query
	q.lastArgs = args
	if q.err != nil {
		return nil, q.err
	}
	return nil, errors.New("recorded: no live db in unit test")
}

var testSearchVectorReadyIdentity = SearchVectorBuildIdentity{
	ProviderProfileID:  "semantic-search-default",
	SourceClass:        "search_documents",
	EmbeddingModelID:   "search-embed-v1",
	VectorIndexVersion: "vector-v1",
}

// TestPostgresSearchVectorReadyStoreIssuesWatermarkProbe pins the probe
// contract: the store reports Signaled=true and issues exactly the
// identity-keyed watermark query with the configured identity bound as
// arguments, even when the probe itself errors (so the handler downgrades to
// unavailable rather than falsely reporting fresh).
func TestPostgresSearchVectorReadyStoreIssuesWatermarkProbe(t *testing.T) {
	t.Parallel()

	rec := &recordingSearchVectorReadyQueryer{}
	store := NewPostgresSearchVectorReadyStore(rec, testSearchVectorReadyIdentity)

	fr, err := store.SearchVectorReadyWatermark(context.Background())

	if err == nil {
		t.Fatal("expected the recorded probe error to propagate")
	}
	if !fr.Signaled {
		t.Fatal("expected Signaled=true even when the probe errors")
	}
	if rec.lastQuery != selectSearchVectorReadyWatermarkQuery {
		t.Fatalf("issued the wrong probe query: %q", rec.lastQuery)
	}
	for _, fragment := range []string{
		"NOT EXISTS",
		"eshu_search_document_projection_state",
		"eshu_search_vector_scope_state",
		"projection.state <> 'ready'",
		"vector_scope.projection_revision <> projection.projection_revision",
	} {
		if !strings.Contains(rec.lastQuery, fragment) {
			t.Fatalf("watermark probe does not fail closed on pending versioned scope state; missing %q in:\n%s", fragment, rec.lastQuery)
		}
	}
	if len(rec.lastArgs) != 4 {
		t.Fatalf("probe args = %d, want 4 (identity tuple)", len(rec.lastArgs))
	}
	if rec.lastArgs[0] != testSearchVectorReadyIdentity.ProviderProfileID ||
		rec.lastArgs[1] != testSearchVectorReadyIdentity.SourceClass ||
		rec.lastArgs[2] != testSearchVectorReadyIdentity.EmbeddingModelID ||
		rec.lastArgs[3] != testSearchVectorReadyIdentity.VectorIndexVersion {
		t.Fatalf("probe args = %+v, want identity %+v", rec.lastArgs, testSearchVectorReadyIdentity)
	}
}

// TestPostgresSearchVectorReadyStoreRequiresDB proves a nil database is a
// reported error rather than a panic or a silently-fresh signal.
func TestPostgresSearchVectorReadyStoreRequiresDB(t *testing.T) {
	t.Parallel()

	store := NewPostgresSearchVectorReadyStore(nil, testSearchVectorReadyIdentity)
	fr, err := store.SearchVectorReadyWatermark(context.Background())
	if err == nil {
		t.Fatal("expected an error for a nil database")
	}
	if !fr.Signaled {
		t.Fatal("expected Signaled=true so the caller reports unavailable, not silently fresh")
	}
}

type readyWatermarkFakeReader struct {
	lastQuery      string
	materializedAt time.Time
}

func (r *readyWatermarkFakeReader) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	r.lastQuery = query
	return &readyWatermarkFakeRows{materializedAt: r.materializedAt}, nil
}

type readyWatermarkFakeRows struct {
	materializedAt time.Time
	done           bool
}

func (r *readyWatermarkFakeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *readyWatermarkFakeRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return errors.New("unexpected scan count")
	}
	ptr, ok := dest[0].(*time.Time)
	if !ok {
		return errors.New("unexpected scan destination")
	}
	*ptr = r.materializedAt
	return nil
}

func (r *readyWatermarkFakeRows) Err() error   { return nil }
func (r *readyWatermarkFakeRows) Close() error { return nil }

// TestPostgresSearchVectorReadyStoreAcceptsDeltaActiveGeneration pins the #8801
// vector-readiness invariant: selectSearchVectorReadyWatermarkQuery binds
// scope.active_generation_id = projection.generation_id without excluding delta
// generations (is_delta), so a ready delta-active generation satisfies vector
// readiness with no SQL change once ListActiveDocuments overlays the delta over
// its base full generation.
func TestPostgresSearchVectorReadyStoreAcceptsDeltaActiveGeneration(t *testing.T) {
	t.Parallel()

	wantAt := time.Date(2026, time.October, 2, 15, 0, 0, 0, time.UTC)
	reader := &readyWatermarkFakeReader{materializedAt: wantAt}
	store := NewPostgresSearchVectorReadyStoreWithReadStore(reader, testSearchVectorReadyIdentity)

	fr, err := store.SearchVectorReadyWatermark(context.Background())
	if err != nil {
		t.Fatalf("SearchVectorReadyWatermark() error = %v", err)
	}
	if !fr.Signaled || !fr.Present || !fr.MaterializedAt.Equal(wantAt) {
		t.Fatalf("freshness = %+v, want Signaled=true Present=true MaterializedAt=%s", fr, wantAt)
	}
	if !strings.Contains(reader.lastQuery, "scope.active_generation_id = projection.generation_id") {
		t.Fatalf("watermark query must bind scope.active_generation_id = projection.generation_id:\n%s", reader.lastQuery)
	}
	if strings.Contains(reader.lastQuery, "is_delta") {
		t.Fatalf("watermark query must not filter out delta-active generations:\n%s", reader.lastQuery)
	}
}
