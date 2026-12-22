// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestEshuSearchDocumentStoreListsActiveDocuments(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.June, 12, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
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
				false,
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

	// Verify the full-generation fast path executes a single atomic SQL
	// statement reading COALESCE(gen.is_delta, false) alongside the rows.
	if len(db.queries) != 1 {
		t.Fatalf("queries = %d, want 1 (single-statement full-generation fast path)", len(db.queries))
	}
	q := db.queries[0].query
	for _, fragment := range []string{
		"fact.fact_kind = $1",
		"fact.is_tombstone = false",
		"scope.active_generation_id = fact.generation_id",
		"LEFT JOIN scope_generations AS gen",
		"COALESCE(gen.is_delta, false)",
		"fact.payload->>'repo_id'",
		"fact.payload->>'source_kind' IN",
		"LIMIT",
	} {
		if !strings.Contains(q, fragment) {
			t.Errorf("query missing %q:\n%s", fragment, q)
		}
	}
	if got, want := db.queries[0].args[0], EshuSearchDocumentFactKind; got != want {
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
		"'/+'",
		"'/\\.(?=/|$)'",
		"'^(?:\\./)+'",
		"$3::text AS generation_id",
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

type fakeReadSnapshotStore struct {
	topResponses []queueFakeRows
	txResponses  []queueFakeRows
	topQueries   int
	beginCalls   int
	txQueries    int
	commitCalls  int
	rollbackCnt  int
}

func (s *fakeReadSnapshotStore) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	s.topQueries++
	if len(s.topResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	r := s.topResponses[0]
	s.topResponses = s.topResponses[1:]
	return &r, nil
}

func (s *fakeReadSnapshotStore) QueryRowContext(context.Context, string, ...any) db.Row { return nil }

func (s *fakeReadSnapshotStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	s.beginCalls++
	return &fakeReadSnapshotTx{store: s}, nil
}

type fakeReadSnapshotTx struct{ store *fakeReadSnapshotStore }

func (tx *fakeReadSnapshotTx) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	tx.store.txQueries++
	if len(tx.store.txResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	r := tx.store.txResponses[0]
	tx.store.txResponses = tx.store.txResponses[1:]
	return &r, nil
}

func (tx *fakeReadSnapshotTx) QueryRowContext(context.Context, string, ...any) db.Row { return nil }
func (tx *fakeReadSnapshotTx) Commit() error                                          { tx.store.commitCalls++; return nil }
func (tx *fakeReadSnapshotTx) Rollback() error                                        { tx.store.rollbackCnt++; return nil }

var _ db.ReadStore = (*fakeReadSnapshotStore)(nil)

func testSearchDocPayloadBytes(t *testing.T, docID string) []byte {
	t.Helper()
	b, err := json.Marshal(eshuSearchDocumentPayload{
		ContentHash: "h-" + docID,
		Document:    searchdocs.Document{ID: docID, RepoID: "r", SourceKind: searchdocs.SourceKindRepositoryFile, Title: docID},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return b
}

func TestEshuSearchDocumentReaderUsesReadOnlySnapshotForDeltaOverlay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	repoPayload := []byte(`{"path":"/repo","delta_generation":true,"delta_relative_paths":["src/a.go"]}`)
	stub := &fakeReadSnapshotStore{
		topResponses: []queueFakeRows{
			// Initial single query sees a delta row (is_delta = true); must NOT return delta-only rows.
			{rows: [][]any{{"f-delta", "scope-1", "gen-delta", "content_entities", now, testSearchDocPayloadBytes(t, "doc:delta"), true}}},
		},
		txResponses: []queueFakeRows{
			{rows: [][]any{{"gen-delta", "commit-base", "commit-base"}}}, // active delta target
			{rows: [][]any{{"scope-1", "gen-base", "completed"}}},        // base full lookup
			{rows: [][]any{{"repository", repoPayload}}},                 // delta repository fact
			{rows: [][]any{{"f-delta", "scope-1", "gen-delta", "content_entities", now, testSearchDocPayloadBytes(t, "doc:delta")}, {"f-base", "scope-1", "gen-delta", "content_entities", now.Add(-time.Minute), testSearchDocPayloadBytes(t, "doc:base")}}}, // overlay rows
		},
	}

	rows, err := NewEshuSearchDocumentReader(stub).ListActiveDocuments(context.Background(), EshuSearchDocumentFilter{ScopeID: "scope-1", Limit: 10})
	if err != nil {
		t.Fatalf("ListActiveDocuments error = %v", err)
	}
	if stub.topQueries != 1 || stub.beginCalls != 1 || stub.commitCalls != 1 || stub.rollbackCnt != 0 || stub.txQueries != 4 {
		t.Fatalf("snapshot lifecycle = top:%d begin:%d tx:%d commit:%d rollback:%d, want 1/1/4/1/0",
			stub.topQueries, stub.beginCalls, stub.txQueries, stub.commitCalls, stub.rollbackCnt)
	}
	if len(rows) != 2 || rows[0].Document.ID != "doc:delta" || rows[1].Document.ID != "doc:base" {
		t.Fatalf("rows = %+v, want [doc:delta, doc:base] overlaid inside snapshot", rows)
	}
	for _, r := range rows {
		if r.GenerationID != "gen-delta" {
			t.Fatalf("row %s generation = %q, want unified gen-delta", r.Document.ID, r.GenerationID)
		}
	}
}

func TestEshuSearchDocumentStoreDeltaToFullMidReadReReadsFullInSnapshot(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	stub := &fakeReadSnapshotStore{
		topResponses: []queueFakeRows{
			// Statement 1 observes delta rows (is_delta = true) right before a full gen activates.
			{rows: [][]any{{"f-delta", "scope-1", "gen-delta", "content_entities", now, testSearchDocPayloadBytes(t, "doc:delta-only"), true}}},
		},
		txResponses: []queueFakeRows{
			{}, // Inside snapshot, active generation is now full (not delta).
			{rows: [][]any{{"f-full", "scope-1", "gen-full-2", "content_entities", now, testSearchDocPayloadBytes(t, "doc:full-complete"), false}}},
		},
	}

	rows, err := NewEshuSearchDocumentReader(stub).ListActiveDocuments(context.Background(), EshuSearchDocumentFilter{ScopeID: "scope-1", Limit: 10})
	if err != nil {
		t.Fatalf("ListActiveDocuments error = %v", err)
	}
	if stub.beginCalls != 1 || stub.commitCalls != 1 || len(rows) != 1 || rows[0].Document.ID != "doc:full-complete" || rows[0].GenerationID != "gen-full-2" {
		t.Fatalf("got rows=%+v begin=%d commit=%d, want gen-full-2 doc:full-complete", rows, stub.beginCalls, stub.commitCalls)
	}
}
