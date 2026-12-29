// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestEshuSearchVectorMetadataSchemaSQL(t *testing.T) {
	t.Parallel()

	sql := EshuSearchVectorMetadataSchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS eshu_search_vector_metadata",
		"scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE",
		"generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE",
		"document_id TEXT NOT NULL",
		"provider_profile_id TEXT NOT NULL",
		"source_class TEXT NOT NULL",
		"embedding_model_id TEXT NOT NULL",
		"embedding_dimensions INTEGER NOT NULL",
		"embedding_content_hash TEXT NOT NULL",
		"vector_index_version TEXT NOT NULL",
		"build_state TEXT NOT NULL",
		"failure_class TEXT NULL",
		"last_success_at TIMESTAMPTZ NULL",
		"PRIMARY KEY (scope_id, generation_id, document_id, provider_profile_id, source_class, embedding_model_id, vector_index_version)",
		"CHECK (build_state IN ('disabled', 'queued', 'building', 'ready', 'failed', 'stale'))",
		"eshu_search_vector_metadata_state_idx",
		"eshu_search_vector_metadata_model_idx",
		"eshu_search_vector_metadata_model_v2_idx",
	} {
		if !containsSQLForTest(sql, want) {
			t.Fatalf("schema missing %q:\n%s", want, sql)
		}
	}
}

func TestEshuSearchVectorMetadataStoreUpsertsBuildState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 14, 21, 0, 0, 0, time.UTC)
	successAt := now.Add(-time.Minute)
	db := &fake.ExecQueryer{}
	store := NewEshuSearchVectorMetadataStore(db)

	err := store.Upsert(context.Background(), EshuSearchVectorMetadata{
		ScopeID:              "repo-1",
		GenerationID:         "gen-active",
		DocumentID:           "searchdoc:code:e-1",
		ProviderProfileID:    "local",
		SourceClass:          "search_documents",
		EmbeddingModelID:     "local-hash-v1",
		EmbeddingDimensions:  384,
		EmbeddingContentHash: "sha256:doc",
		VectorIndexVersion:   "vector-v1",
		BuildState:           EshuSearchVectorBuildStateReady,
		FailureClass:         "",
		CreatedAt:            now,
		UpdatedAt:            now,
		LastSuccessAt:        &successAt,
	})
	if err != nil {
		t.Fatalf("Upsert error = %v", err)
	}
	if len(db.Execs) != 1 {
		t.Fatalf("execs = %d, want 1", len(db.Execs))
	}
	exec := db.Execs[0]
	for _, want := range []string{
		"INSERT INTO eshu_search_vector_metadata",
		"ON CONFLICT (scope_id, generation_id, document_id, provider_profile_id, source_class, embedding_model_id, vector_index_version) DO UPDATE",
		"build_state = EXCLUDED.build_state",
		"failure_class = EXCLUDED.failure_class",
		"last_success_at = EXCLUDED.last_success_at",
	} {
		if !strings.Contains(exec.Query, want) {
			t.Fatalf("upsert query missing %q:\n%s", want, exec.Query)
		}
	}
	if got, want := len(exec.Args), 14; got != want {
		t.Fatalf("upsert arg count = %d, want %d", got, want)
	}
}

func TestEshuSearchVectorMetadataStoreRejectsInvalidRowsBeforeWrite(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewEshuSearchVectorMetadataStore(db)

	err := store.Upsert(context.Background(), EshuSearchVectorMetadata{
		ScopeID:            "repo-1",
		GenerationID:       "gen-active",
		DocumentID:         "searchdoc:code:e-1",
		ProviderProfileID:  "local",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
		BuildState:         EshuSearchVectorBuildState("unknown"),
	})
	if err == nil {
		t.Fatal("Upsert error = nil, want validation error")
	}
	for _, want := range []string{
		"positive embedding dimensions",
		"embedding content hash",
		"invalid eshu search vector build state",
		"created_at",
		"updated_at",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("validation error missing %q: %v", want, err)
		}
	}
	if len(db.Execs) != 0 {
		t.Fatalf("execs = %d, want 0", len(db.Execs))
	}
}

func TestEshuSearchVectorMetadataStoreListsOnlyActiveGeneration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 14, 21, 5, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{
				"repo-1",
				"gen-active",
				"searchdoc:code:e-1",
				"semantic-search-default",
				"search_documents",
				"local-hash-v1",
				int64(384),
				"sha256:active",
				"vector-v1",
				string(EshuSearchVectorBuildStateReady),
				"",
				now,
				now,
				sql.NullTime{Time: now, Valid: true},
			}}},
		},
	}
	store := NewEshuSearchVectorMetadataStore(db)

	rows, err := store.ListActive(context.Background(), EshuSearchVectorMetadataFilter{
		ScopeID:            "repo-1",
		ProviderProfileID:  "semantic-search-default",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
		Limit:              10,
	})
	if err != nil {
		t.Fatalf("ListActive error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if got, want := rows[0].GenerationID, "gen-active"; got != want {
		t.Fatalf("generation = %q, want %q", got, want)
	}
	if len(db.Queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(db.Queries))
	}
	q := db.Queries[0].Query
	for _, want := range []string{
		"JOIN ingestion_scopes scope",
		"scope.active_generation_id = meta.generation_id",
		"meta.scope_id = $1",
		"meta.provider_profile_id = $2",
		"meta.source_class = $3",
		"meta.embedding_model_id = $4",
		"meta.vector_index_version = $5",
		"ORDER BY meta.document_id ASC",
		"LIMIT $6",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("active list query missing %q:\n%s", want, q)
		}
	}
}

func TestEshuSearchVectorMetadataStoreClampsActiveListLimit(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{}},
	}
	store := NewEshuSearchVectorMetadataStore(db)

	rows, err := store.ListActive(context.Background(), EshuSearchVectorMetadataFilter{
		ScopeID:            "repo-1",
		ProviderProfileID:  "local",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
		Limit:              1000,
	})
	if err != nil {
		t.Fatalf("ListActive error = %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}
	if len(db.Queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(db.Queries))
	}
	if got, want := db.Queries[0].Args[5], 500; got != want {
		t.Fatalf("limit arg = %v, want %d", got, want)
	}
}

func TestEshuSearchVectorMetadataStoreFiltersActiveListByDocumentIDs(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{}},
	}
	store := NewEshuSearchVectorMetadataStore(db)

	_, err := store.ListActive(context.Background(), EshuSearchVectorMetadataFilter{
		ScopeID:            "repo-1",
		ProviderProfileID:  "local",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
		DocumentIDs:        []string{"", "searchdoc:code:e-2", "searchdoc:code:e-1", "searchdoc:code:e-2"},
		Limit:              10,
	})
	if err != nil {
		t.Fatalf("ListActive error = %v", err)
	}
	if len(db.Queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(db.Queries))
	}
	q := db.Queries[0].Query
	for _, want := range []string{
		"meta.document_id = ANY($6)",
		"LIMIT $7",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("active list query missing %q:\n%s", want, q)
		}
	}
	gotDocumentIDs := fmt.Sprint(db.Queries[0].Args[5])
	for _, want := range []string{"searchdoc:code:e-1", "searchdoc:code:e-2"} {
		if !strings.Contains(gotDocumentIDs, want) {
			t.Fatalf("document ids arg = %v, want %s", gotDocumentIDs, want)
		}
	}
	if got, want := db.Queries[0].Args[6], 10; got != want {
		t.Fatalf("limit arg = %v, want %d", got, want)
	}
}

func TestEshuSearchVectorMetadataStoreReadsBoundedStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 14, 21, 10, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				{"gen-active", string(EshuSearchVectorBuildStateReady), int64(8), now, sql.NullTime{Time: now, Valid: true}},
				{"gen-active", string(EshuSearchVectorBuildStateFailed), int64(2), now, sql.NullTime{}},
			}},
		},
	}
	store := NewEshuSearchVectorMetadataStore(db)

	status, err := store.Status(context.Background(), EshuSearchVectorStatusRequest{
		ScopeID:            "repo-1",
		ProviderProfileID:  "local",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
	})
	if err != nil {
		t.Fatalf("Status error = %v", err)
	}
	if got, want := status.ActiveGenerationID, "gen-active"; got != want {
		t.Fatalf("active generation = %q, want %q", got, want)
	}
	if got, want := status.StateCounts[EshuSearchVectorBuildStateReady], 8; got != want {
		t.Fatalf("ready count = %d, want %d", got, want)
	}
	if got, want := status.StateCounts[EshuSearchVectorBuildStateFailed], 2; got != want {
		t.Fatalf("failed count = %d, want %d", got, want)
	}
	if got, want := status.VectorCount, 10; got != want {
		t.Fatalf("vector count = %d, want %d", got, want)
	}
	q := db.Queries[0].Query
	for _, want := range []string{
		"JOIN ingestion_scopes scope",
		"scope.active_generation_id = meta.generation_id",
		"meta.provider_profile_id = $2",
		"meta.source_class = $3",
		"GROUP BY scope.active_generation_id, meta.build_state",
		"COUNT(*)",
		"MAX(meta.updated_at)",
		"MAX(meta.last_success_at)",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("status query missing %q:\n%s", want, q)
		}
	}
}
