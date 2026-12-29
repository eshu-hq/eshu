// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type searchVectorQueryOnly struct{ queryer db.Queryer }

func (q searchVectorQueryOnly) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.queryer.QueryContext(ctx, query, args...)
}

func TestEshuSearchVectorQueryOnlyReaders(t *testing.T) {
	t.Parallel()

	metadataDB := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}, {}}}
	metadata := NewEshuSearchVectorMetadataReader(searchVectorQueryOnly{metadataDB})
	if _, writable := any(metadata).(db.Executor); writable {
		t.Fatal("metadata reader exposes ExecContext")
	}
	metadataFilter := EshuSearchVectorMetadataFilter{
		ScopeID: "repo-1", ProviderProfileID: "local", SourceClass: "search_documents",
		EmbeddingModelID: "local-hash-v1", VectorIndexVersion: "vector-v1", Limit: 10,
	}
	if _, err := metadata.ListActive(context.Background(), metadataFilter); err != nil {
		t.Fatalf("metadata ListActive: %v", err)
	}
	if _, err := metadata.Status(context.Background(), EshuSearchVectorStatusRequest{
		ScopeID: "repo-1", ProviderProfileID: "local", SourceClass: "search_documents",
		EmbeddingModelID: "local-hash-v1", VectorIndexVersion: "vector-v1",
	}); err != nil {
		t.Fatalf("metadata Status: %v", err)
	}
	if got := len(metadataDB.Queries); got != 2 {
		t.Fatalf("metadata queries = %d, want 2", got)
	}
	if got := metadataDB.Queries[0].Query; got != listActiveEshuSearchVectorMetadataSQL {
		t.Fatal("metadata reader changed ListActive SQL")
	}
	if got := metadataDB.Queries[1].Query; got != eshuSearchVectorStatusSQL {
		t.Fatal("metadata reader changed Status SQL")
	}
	if got := len(metadataDB.Execs); got != 0 {
		t.Fatalf("metadata writes = %d, want 0", got)
	}

	valueDB := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	values := NewEshuSearchVectorValueReader(searchVectorQueryOnly{valueDB})
	if _, writable := any(values).(db.Executor); writable {
		t.Fatal("value reader exposes ExecContext")
	}
	if _, err := values.ListActive(context.Background(), EshuSearchVectorValueFilter{
		ScopeID: "repo-1", ProviderProfileID: "local", SourceClass: "search_documents",
		EmbeddingModelID: "local-hash-v1", VectorIndexVersion: "vector-v1", Limit: 10,
	}); err != nil {
		t.Fatalf("value ListActive: %v", err)
	}
	if got := len(valueDB.Queries); got != 1 {
		t.Fatalf("value queries = %d, want 1", got)
	}
	if got := valueDB.Queries[0].Query; got != listActiveEshuSearchVectorValuesSQL {
		t.Fatal("value reader changed ListActive SQL")
	}
	if got := len(valueDB.Execs); got != 0 {
		t.Fatalf("value writes = %d, want 0", got)
	}
}
