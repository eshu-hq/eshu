// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"context"
	"strings"
	"testing"
	"time"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestEshuSearchDocumentStoreListsPendingVectorDocumentsForScopes(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.July, 3, 13, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{
				"reducer_eshu_search_document:pending",
				"scope-a",
				"gen-a",
				"content_entities",
				observedAt,
				"projected-hash",
				[]byte(`{"document":{"ID":"doc-a","RepoID":"repo-a","SourceKind":"code_entity","Title":"Handler","TruthScope":{"Level":"derived"},"Freshness":{"State":"fresh"}}}`),
			}}},
		},
	}
	store := NewEshuSearchDocumentStore(db)

	rows, err := store.ListPendingVectorDocumentsForScopes(context.Background(), EshuSearchVectorDocumentBatchFilter{
		Scopes: []EshuSearchVectorDocumentScope{
			{ScopeID: "scope-a", GenerationID: "gen-a", RepoID: "repo-a", AfterDocumentID: "doc-cursor-a"},
			{ScopeID: "scope-b", GenerationID: "gen-b", RepoID: "repo-b"},
		},
		SourceKinds:        []searchdocs.SourceKind{searchdocs.SourceKindCodeEntity},
		ProviderProfileID:  "local",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
		Limit:              500,
	})
	if err != nil {
		t.Fatalf("ListPendingVectorDocumentsForScopes error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if got, want := rows[0].Document.ID, "doc-a"; got != want {
		t.Fatalf("document id = %q, want %q", got, want)
	}
	if got, want := rows[0].ContentHash, "projected-hash"; got != want {
		t.Fatalf("content hash = %q, want %q", got, want)
	}

	q := db.Queries[0].Query
	for _, fragment := range []string{
		"WITH selected(scope_id, generation_id, repo_id, after_document_id) AS (VALUES",
		"JOIN LATERAL",
		"FROM eshu_search_index_documents AS doc",
		"doc.content_hash",
		"scope.active_generation_id = doc.generation_id",
		"doc.scope_id = selected.scope_id",
		"doc.generation_id = selected.generation_id",
		"doc.document_id > selected.after_document_id",
		"doc.repo_id = selected.repo_id",
		"scope.scope_kind = 'repository'",
		"doc.source_kind IN",
		"meta.embedding_content_hash = doc.content_hash",
		"LEFT JOIN eshu_search_vector_values value",
		"meta.build_state = 'disabled'",
		"meta.build_state = 'ready'",
		"value.document_id IS NOT NULL",
		"-- OFFSET 0 prevents the planner from un-nesting this NOT EXISTS into a full-scope anti-join (#5063).",
		"OFFSET 0",
		"ORDER BY doc.document_id",
		"LIMIT",
	} {
		if !strings.Contains(q, fragment) {
			t.Errorf("query missing %q:\n%s", fragment, q)
		}
	}
	for _, forbidden := range []string{"fact_records", "fact.payload"} {
		if strings.Contains(q, forbidden) {
			t.Fatalf("batched pending vector document query contains forbidden fragment %q:\n%s", forbidden, q)
		}
	}
}

func TestEshuSearchDocumentStoreBatchFilterDoesNotMutateCallerScopes(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: nil}},
	}
	store := NewEshuSearchDocumentStore(db)
	filter := EshuSearchVectorDocumentBatchFilter{
		Scopes: []EshuSearchVectorDocumentScope{
			{ScopeID: " scope-a ", GenerationID: " gen-a ", RepoID: " repo-a ", AfterDocumentID: " doc-9 "},
		},
		ProviderProfileID:  " local ",
		SourceClass:        " search_documents ",
		EmbeddingModelID:   " local-hash-v1 ",
		VectorIndexVersion: " vector-v1 ",
		Limit:              500,
	}

	if _, err := store.ListPendingVectorDocumentsForScopes(context.Background(), filter); err != nil {
		t.Fatalf("ListPendingVectorDocumentsForScopes error = %v", err)
	}

	if got, want := filter.Scopes[0].ScopeID, " scope-a "; got != want {
		t.Fatalf("caller scope id mutated to %q, want %q", got, want)
	}
	if got, want := filter.Scopes[0].GenerationID, " gen-a "; got != want {
		t.Fatalf("caller generation id mutated to %q, want %q", got, want)
	}
	if got, want := filter.Scopes[0].RepoID, " repo-a "; got != want {
		t.Fatalf("caller repo id mutated to %q, want %q", got, want)
	}
	if got, want := filter.Scopes[0].AfterDocumentID, " doc-9 "; got != want {
		t.Fatalf("caller document cursor mutated to %q, want %q", got, want)
	}
}

func TestEshuSearchDocumentStoreBatchFilterAllowsBoundedTailLimit(t *testing.T) {
	t.Parallel()

	filter := normalizeEshuSearchVectorDocumentBatchFilter(EshuSearchVectorDocumentBatchFilter{
		Limit: 50001,
	})
	if got, want := filter.Limit, 50000; got != want {
		t.Fatalf("limit = %d, want bounded tail limit %d", got, want)
	}
}
