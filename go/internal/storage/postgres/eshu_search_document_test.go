// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
)

func TestEshuSearchDocumentStoreListsActiveDocuments(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.June, 12, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{}, // active-delta target probe: active generation is full, not delta
			{rows: [][]any{{
				"reducer_eshu_search_document:abc",
				"scope-1",
				"gen-1",
				"content_entities",
				observedAt,
				[]byte(`{
					"reducer_domain":"eshu_search_document",
					"scope_id":"scope-1",
					"generation_id":"gen-1",
					"content_hash":"projected-hash",
					"repo_id":"repo-1",
					"source_kind":"code_entity",
					"document":{
						"ID":"searchdoc:content_entity:e-1",
						"RepoID":"repo-1",
						"SourceKind":"code_entity",
						"Title":"Function Handle",
						"GraphHandles":[{"Kind":"content_entity","ID":"e-1"}],
						"TruthScope":{"Level":"derived","Basis":"content_index"},
						"Freshness":{"State":"fresh"}
					}
				}`),
			}}},
		},
	}
	store := NewEshuSearchDocumentStore(db)

	rows, err := store.ListActiveDocuments(context.Background(), EshuSearchDocumentFilter{
		ScopeID:     "scope-1",
		RepoID:      "repo-1",
		SourceKinds: []searchdocs.SourceKind{searchdocs.SourceKindCodeEntity},
		Limit:       25,
	})
	if err != nil {
		t.Fatalf("ListActiveDocuments error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Document.ID != "searchdoc:content_entity:e-1" {
		t.Errorf("document id = %q", row.Document.ID)
	}
	if row.Document.TruthScope.Level != searchdocs.TruthLevelDerived {
		t.Errorf("truth level = %q, want derived", row.Document.TruthScope.Level)
	}
	if row.GenerationID != "gen-1" {
		t.Errorf("generation = %q, want gen-1", row.GenerationID)
	}
	if row.ContentHash != "projected-hash" {
		t.Errorf("content hash = %q, want projected-hash", row.ContentHash)
	}

	// Verify the full-generation fast path runs the delta probe followed by the
	// unchanged active-generation query with all requested filters.
	if len(db.queries) != 2 {
		t.Fatalf("queries = %d, want 2 (active delta probe + active document query)", len(db.queries))
	}
	if db.queries[0].query != eshuSearchDocumentActiveDeltaTargetQuery {
		t.Fatalf("query[0] = %q, want active delta target probe", db.queries[0].query)
	}
	q := db.queries[1].query
	for _, fragment := range []string{
		"fact.fact_kind = $1",
		"fact.is_tombstone = false",
		"scope.active_generation_id = fact.generation_id",
		"fact.payload->>'repo_id'",
		"fact.payload->>'source_kind' IN",
		"LIMIT",
	} {
		if !strings.Contains(q, fragment) {
			t.Errorf("query missing %q:\n%s", fragment, q)
		}
	}
	if got, want := db.queries[1].args[0], EshuSearchDocumentFactKind; got != want {
		t.Errorf("fact kind arg = %v, want %v", got, want)
	}
}

func TestEshuSearchDocumentStoreDeltaOverlayQueryShape(t *testing.T) {
	t.Parallel()

	query, args := buildEshuSearchDocumentDeltaOverlayQuery(
		EshuSearchDocumentFilter{
			ScopeID:     "scope-1",
			RepoID:      "repo-1",
			SourceKinds: []searchdocs.SourceKind{searchdocs.SourceKindCodeEntity},
			Languages:   []string{"go"},
			Limit:       25,
			Offset:      50,
		},
		"gen-delta",
		"gen-base",
		[]string{"/repo/src/a.go", "src/a.go"},
	)
	for _, fragment := range []string{
		"WITH delta_override AS (",
		"UNION ALL",
		"fact.generation_id = $3",
		"fact.generation_id = $4",
		"ov.stable_fact_key = fact.stable_fact_key",
		"ov.document_id =",
		"fact.payload->'document'->>'Path'",
		"fact.payload->>'repo_id'",
		"fact.payload->>'source_kind' IN",
		"jsonb_array_elements_text",
		"ORDER BY observed_at DESC, fact_id ASC",
		"LIMIT $9 OFFSET $10",
	} {
		if !strings.Contains(query, fragment) {
			t.Errorf("delta overlay query missing %q:\n%s", fragment, query)
		}
	}
	if got, want := len(args), 10; got != want {
		t.Fatalf("args = %d, want %d (%v)", got, want, args)
	}
	if args[0] != EshuSearchDocumentFactKind || args[1] != "scope-1" || args[2] != "gen-delta" || args[3] != "gen-base" {
		t.Fatalf("leading args = %v, want [kind scope-1 gen-delta gen-base]", args[:4])
	}
	if args[8] != 25 || args[9] != 50 {
		t.Fatalf("limit/offset args = %v, want [25 50]", args[8:10])
	}
}

func TestEshuSearchDocumentStoreAnchorsExplicitGeneration(t *testing.T) {
	t.Parallel()

	query, args := buildEshuSearchDocumentQuery(EshuSearchDocumentFilter{
		ScopeID:      "scope-1",
		GenerationID: "gen-anchor",
		Limit:        25,
	})
	if strings.Contains(query, "scope.active_generation_id = fact.generation_id") {
		t.Fatalf("query should not require current active generation when anchored:\n%s", query)
	}
	if !strings.Contains(query, "fact.generation_id = $3") {
		t.Fatalf("query missing explicit generation predicate:\n%s", query)
	}
	if got, want := args[2], "gen-anchor"; got != want {
		t.Fatalf("generation arg = %v, want %v", got, want)
	}
}

func TestEshuSearchDocumentStoreListsPendingVectorDocuments(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.July, 3, 10, 30, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{
				"reducer_eshu_search_document:pending",
				"scope-1",
				"gen-1",
				"content_entities",
				observedAt,
				"projected-hash",
				[]byte(`{
					"document":{
						"ID":"searchdoc:content_entity:e-pending",
						"RepoID":"repo-1",
						"SourceKind":"code_entity",
						"Title":"Pending Function",
						"TruthScope":{"Level":"derived"},
						"Freshness":{"State":"fresh"}
					}
				}`),
			}}},
		},
	}
	store := NewEshuSearchDocumentStore(db)

	rows, err := store.ListPendingVectorDocuments(context.Background(), EshuSearchVectorDocumentFilter{
		EshuSearchDocumentFilter: EshuSearchDocumentFilter{
			ScopeID:     "scope-1",
			RepoID:      "repo-1",
			SourceKinds: []searchdocs.SourceKind{searchdocs.SourceKindCodeEntity},
			Limit:       25,
		},
		ProviderProfileID:  "semantic-search-default",
		SourceClass:        "search_documents",
		EmbeddingModelID:   "local-hash-v1",
		VectorIndexVersion: "vector-v1",
	})
	if err != nil {
		t.Fatalf("ListPendingVectorDocuments error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if got, want := rows[0].Document.ID, "searchdoc:content_entity:e-pending"; got != want {
		t.Fatalf("document id = %q, want %q", got, want)
	}
	if got, want := rows[0].ContentHash, "projected-hash"; got != want {
		t.Fatalf("content hash = %q, want %q", got, want)
	}
	if len(db.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(db.queries))
	}
	q := db.queries[0].query
	for _, fragment := range []string{
		"FROM eshu_search_index_documents AS doc",
		"doc.content_hash",
		"scope.active_generation_id = doc.generation_id",
		"scope.scope_kind = 'repository'",
		"WHERE meta.scope_id = doc.scope_id",
		"meta.document_id = doc.document_id",
		"meta.provider_profile_id =",
		"meta.source_class =",
		"meta.embedding_model_id =",
		"meta.vector_index_version =",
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
	if strings.Contains(q, "fact_records") || strings.Contains(q, "fact.payload") {
		t.Fatalf("pending vector document query should use the persisted search index, not fact_records payload scans:\n%s", q)
	}
}

func TestEshuSearchDocumentStoreRequiresScope(t *testing.T) {
	t.Parallel()

	store := NewEshuSearchDocumentStore(&fakeExecQueryer{})
	if _, err := store.ListActiveDocuments(context.Background(), EshuSearchDocumentFilter{}); err == nil {
		t.Fatal("expected error when scope id is missing")
	}
}

func TestEshuSearchDocumentStoreRequiresDatabase(t *testing.T) {
	t.Parallel()

	if _, err := (EshuSearchDocumentStore{}).ListActiveDocuments(context.Background(), EshuSearchDocumentFilter{ScopeID: "scope-1"}); err == nil {
		t.Fatal("expected error when database is nil")
	}
}

func TestEshuSearchDocumentStoreLanguageFilterAppendsLabelPredicate(t *testing.T) {
	t.Parallel()

	query, args := buildEshuSearchDocumentQuery(EshuSearchDocumentFilter{
		ScopeID:   "scope-1",
		Languages: []string{"go", "python"},
		Limit:     25,
	})
	if !strings.Contains(query, "jsonb_array_elements_text") {
		t.Errorf("query missing jsonb_array_elements_text for language filter:\n%s", query)
	}
	// Language values must arrive as parameterised args, not interpolated into SQL.
	if strings.Contains(query, "language:go") {
		t.Errorf("language value was interpolated into SQL instead of parameterised:\n%s", query)
	}
	found := false
	for _, arg := range args {
		if langs, ok := arg.([]string); ok {
			for _, l := range langs {
				if strings.HasPrefix(l, "language:") {
					found = true
					break
				}
			}
		}
	}
	if !found {
		t.Errorf("expected a []string arg containing language: prefixed values; args = %#v", args)
	}
}

func TestEshuSearchDocumentStoreNoLanguageFilterOmitsLabelPredicate(t *testing.T) {
	t.Parallel()

	query, _ := buildEshuSearchDocumentQuery(EshuSearchDocumentFilter{
		ScopeID: "scope-1",
		Limit:   25,
	})
	if strings.Contains(query, "jsonb_array_elements_text") {
		t.Errorf("query unexpectedly contains language filter when no languages requested:\n%s", query)
	}
}

func TestEshuSearchDocumentFilterCapsLimit(t *testing.T) {
	t.Parallel()

	got := normalizeEshuSearchDocumentFilter(EshuSearchDocumentFilter{ScopeID: "s", Limit: 10000})
	if got.Limit != eshuSearchDocumentMaxLimit {
		t.Errorf("limit = %d, want %d", got.Limit, eshuSearchDocumentMaxLimit)
	}
	def := normalizeEshuSearchDocumentFilter(EshuSearchDocumentFilter{ScopeID: "s"})
	if def.Limit != eshuSearchDocumentDefaultLimit {
		t.Errorf("default limit = %d, want %d", def.Limit, eshuSearchDocumentDefaultLimit)
	}
}
