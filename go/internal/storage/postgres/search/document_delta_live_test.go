// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8801 disposable PostgreSQL 18 proof of delta-active search-document overlay, unified GenerationID anchored paging through sqlReadStore, chained union-base resolution, and unclean-path suppression; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

// TestEshuSearchDocumentStoreDeltaActiveOverlayLive proves that when a
// repository scope's active generation is a delta with a resolvable,
// non-pruned base full generation (#8801), ListActiveDocuments overlays the
// delta's live curated search documents over the base full generation's
// untouched documents in SQL with bounded LIMIT/OFFSET pagination, honoring
// RepoID, SourceKinds, and Languages filters, and failing closed to the
// delta's own rows when no usable base exists.
func TestEshuSearchDocumentStoreDeltaActiveOverlayLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	sqlDB, _ := openSearchLiveSchema(ctx, t, "eshu_8801_searchdoc_delta")
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: sqlDB}); err != nil {
		t.Fatalf("postgres.ApplyBootstrap: %v", err)
	}
	store := search.NewEshuSearchDocumentStore(postgres.SQLDB{DB: sqlDB})
	baseTime := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)

	t.Run("active delta overlays base full and honors filters and pagination", func(t *testing.T) {
		scopeID := "scope-search-delta-ok"
		repoID := "repo-search-delta-ok"
		seedSearchDocDeltaScope(ctx, t, sqlDB, searchDocDeltaFixture{
			scopeID:       scopeID,
			baseGen:       "gen-base",
			baseCommit:    "commit-base",
			baseStatus:    "superseded",
			deltaGen:      "gen-delta",
			deltaBaseline: "commit-base",
			deltaUnion:    "commit-base",
			repoPath:      "/repo",
			changedPaths:  []string{"src/updated.go"},
			deletedPaths:  []string{"src/deleted.go"},
			hasRepoFact:   true,
		})

		// Base full generation documents.
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-f-untouched-a", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:file:a",
			docID:     "doc:file:a", repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile,
			path: "src/untouched_a.go", title: "File untouched_a.go", labels: []string{"language:go"},
			observedAt: baseTime.Add(1 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-e-untouched-a", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:entity:a",
			docID:     "doc:entity:a", repoID: repoID, sourceKind: searchdocs.SourceKindCodeEntity,
			path: "src/untouched_a.go", title: "Func Keep", labels: []string{"language:go"},
			observedAt: baseTime.Add(2 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-f-untouched-b", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:file:b",
			docID:     "doc:file:b", repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile,
			path: "src/untouched_b.py", title: "File untouched_b.py", labels: []string{"language:python"},
			observedAt: baseTime.Add(3 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-f-updated-old", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:file:updated",
			docID:     "doc:file:updated", repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile,
			path: "src/updated.go", title: "File updated.go v1", labels: []string{"language:go"},
			observedAt: baseTime.Add(4 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-e-updated-removed", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:entity:old",
			docID:     "doc:entity:old", repoID: repoID, sourceKind: searchdocs.SourceKindCodeEntity,
			path: "src/updated.go", title: "Func OldRemoved", labels: []string{"language:go"},
			observedAt: baseTime.Add(5 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-f-deleted", scopeID: scopeID, generationID: "gen-base",
			stableKey: "eshu_search_document:" + scopeID + ":gen-base:doc:file:deleted",
			docID:     "doc:file:deleted", repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile,
			path: "src/deleted.go", title: "File deleted.go", labels: []string{"language:go"},
			observedAt: baseTime.Add(6 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "base-r-tombstoned", scopeID: scopeID, generationID: "gen-base",
			stableKey: "stable:runtime:tombstoned",
			docID:     "doc:runtime:tombstoned", repoID: repoID, sourceKind: searchdocs.SourceKindRuntimeSummary,
			path: "", title: "Runtime Tombstoned", labels: []string{"runtime"},
			observedAt: baseTime.Add(7 * time.Minute),
		})

		// Delta generation documents: updated file, new entity, and stable_fact_key tombstone.
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "delta-f-updated-new", scopeID: scopeID, generationID: "gen-delta",
			stableKey: "eshu_search_document:" + scopeID + ":gen-delta:doc:file:updated",
			docID:     "doc:file:updated", repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile,
			path: "src/updated.go", title: "File updated.go v2", labels: []string{"language:go"},
			observedAt: baseTime.Add(10 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "delta-e-updated-new", scopeID: scopeID, generationID: "gen-delta",
			stableKey: "eshu_search_document:" + scopeID + ":gen-delta:doc:entity:new",
			docID:     "doc:entity:new", repoID: repoID, sourceKind: searchdocs.SourceKindCodeEntity,
			path: "src/updated.go", title: "Func NewAdded", labels: []string{"language:go"},
			observedAt: baseTime.Add(11 * time.Minute),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "delta-r-tombstone", scopeID: scopeID, generationID: "gen-delta",
			stableKey: "stable:runtime:tombstoned",
			docID:     "doc:runtime:tombstoned", repoID: repoID, sourceKind: searchdocs.SourceKindRuntimeSummary,
			path: "", title: "Runtime Tombstoned", labels: []string{"runtime"},
			observedAt: baseTime.Add(12 * time.Minute), tombstone: true,
		})

		all, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
			ScopeID: scopeID, RepoID: repoID, Limit: 50,
		})
		if err != nil {
			t.Fatalf("ListActiveDocuments() error = %v", err)
		}
		gotIDs := make([]string, 0, len(all))
		titlesByID := make(map[string]string, len(all))
		for _, row := range all {
			if row.GenerationID != "gen-delta" {
				t.Fatalf("row %s generation_id = %q, want unified gen-delta", row.Document.ID, row.GenerationID)
			}
			gotIDs = append(gotIDs, row.Document.ID)
			titlesByID[row.Document.ID] = row.Document.Title
		}
		// Ordered by observed_at DESC, fact_id ASC:
		wantOrder := []string{
			"doc:entity:new",
			"doc:file:updated",
			"doc:file:b",
			"doc:entity:a",
			"doc:file:a",
		}
		if !reflect.DeepEqual(gotIDs, wantOrder) {
			t.Fatalf("active doc ids = %v, want %v", gotIDs, wantOrder)
		}
		if got := titlesByID["doc:file:updated"]; got != "File updated.go v2" {
			t.Fatalf("updated doc title = %q, want v2", got)
		}

		// SourceKinds filter.
		entities, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
			ScopeID:     scopeID,
			SourceKinds: []searchdocs.SourceKind{searchdocs.SourceKindCodeEntity},
			Limit:       50,
		})
		if err != nil {
			t.Fatalf("ListActiveDocuments(code_entity) error = %v", err)
		}
		if got, want := searchDocIDs(entities), []string{"doc:entity:new", "doc:entity:a"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("code_entity ids = %v, want %v", got, want)
		}

		// Languages filter.
		pyDocs, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
			ScopeID:   scopeID,
			Languages: []string{"python"},
			Limit:     50,
		})
		if err != nil {
			t.Fatalf("ListActiveDocuments(python) error = %v", err)
		}
		if got, want := searchDocIDs(pyDocs), []string{"doc:file:b"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("python ids = %v, want %v", got, want)
		}

		// SQL LIMIT/OFFSET pagination matches the full ordered sequence with no duplicates or gaps.
		var paged []string
		for offset := 0; ; offset += 2 {
			page, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
				ScopeID: scopeID, RepoID: repoID, Limit: 2, Offset: offset,
			})
			if err != nil {
				t.Fatalf("ListActiveDocuments(offset=%d) error = %v", offset, err)
			}
			paged = append(paged, searchDocIDs(page)...)
			if len(page) < 2 {
				break
			}
		}
		if !reflect.DeepEqual(paged, wantOrder) {
			t.Fatalf("paged ids = %v, want %v", paged, wantOrder)
		}

		// Anchored multi-page read (searchvector.Builder contract): page 1 runs
		// unanchored, page 2+ anchors on page1[0].GenerationID ("gen-delta").
		// Also verify sqlReadStore (BeginReadOnlySnapshot) serves identical pages.
		reader := search.NewEshuSearchDocumentReader(postgres.NewSQLReadStore(sqlDB))
		var anchoredPaged []string
		anchorGen := ""
		for offset := 0; ; offset += 2 {
			page, err := reader.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
				ScopeID: scopeID, GenerationID: anchorGen, RepoID: repoID, Limit: 2, Offset: offset,
			})
			if err != nil {
				t.Fatalf("ListActiveDocuments(anchored offset=%d) error = %v", offset, err)
			}
			for _, row := range page {
				if anchorGen == "" {
					anchorGen = row.GenerationID
				}
				if row.GenerationID != "gen-delta" {
					t.Fatalf("anchored page row %s generation = %q, want gen-delta", row.Document.ID, row.GenerationID)
				}
			}
			anchoredPaged = append(anchoredPaged, searchDocIDs(page)...)
			if len(page) < 2 {
				break
			}
		}
		if !reflect.DeepEqual(anchoredPaged, wantOrder) {
			t.Fatalf("anchored paged ids = %v, want %v", anchoredPaged, wantOrder)
		}

		// Explicit GenerationID anchor on base full generation returns only base rows.
		baseOnly, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{
			ScopeID: scopeID, GenerationID: "gen-base", Limit: 50,
		})
		if err != nil {
			t.Fatalf("ListActiveDocuments(gen-base) error = %v", err)
		}
		for _, row := range baseOnly {
			if row.GenerationID != "gen-base" {
				t.Fatalf("base anchored row generation = %q, want gen-base", row.GenerationID)
			}
		}
	})

	t.Run("unclean stored base paths match path.Clean suppression", func(t *testing.T) {
		scopeID := "scope-search-delta-unclean-paths"
		repoID := "repo-unclean"
		seedSearchDocDeltaScope(ctx, t, sqlDB, searchDocDeltaFixture{
			scopeID: scopeID, baseGen: "gen-u-base", baseCommit: "c-u", baseStatus: "superseded",
			deltaGen: "gen-u-delta", deltaBaseline: "c-u", deltaUnion: "c-u",
			repoPath: "/repo", changedPaths: []string{"src/a.go"}, hasRepoFact: true,
		})
		for i, rawPath := range []string{"././src/a.go", "src//a.go", "src/./a.go"} {
			insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
				factID: "u-base-drop-" + string(rune('0'+i)), scopeID: scopeID, generationID: "gen-u-base",
				stableKey: "k-u-drop-" + string(rune('0'+i)), docID: "doc:drop:" + string(rune('0'+i)),
				repoID: repoID, sourceKind: searchdocs.SourceKindRepositoryFile, path: rawPath, title: rawPath,
				observedAt: baseTime.Add(time.Duration(i) * time.Second),
			})
		}
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "u-base-keep", scopeID: scopeID, generationID: "gen-u-base",
			stableKey: "k-u-keep", docID: "doc:keep", repoID: repoID,
			sourceKind: searchdocs.SourceKindRepositoryFile, path: "././src//keep.go", title: "keep",
			observedAt: baseTime.Add(10 * time.Second),
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "u-delta-a", scopeID: scopeID, generationID: "gen-u-delta",
			stableKey: "k-u-delta", docID: "doc:delta-a", repoID: repoID,
			sourceKind: searchdocs.SourceKindRepositoryFile, path: "src/a.go", title: "a v2",
			observedAt: baseTime.Add(20 * time.Second),
		})
		rows, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: scopeID, Limit: 20})
		if err != nil {
			t.Fatalf("ListActiveDocuments(unclean) error = %v", err)
		}
		if got, want := searchDocIDs(rows), []string{"doc:delta-a", "doc:keep"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("unclean path overlay ids = %v, want %v", got, want)
		}
	})

	t.Run("chained delta resolves union base commit", func(t *testing.T) {
		scopeID := "scope-search-delta-chained"
		repoID := "repo-search-delta-chained"
		seedSearchDocDeltaScope(ctx, t, sqlDB, searchDocDeltaFixture{
			scopeID:       scopeID,
			baseGen:       "gen-c-base",
			baseCommit:    "commit-c-base",
			baseStatus:    "superseded",
			deltaGen:      "gen-c-delta-2",
			deltaBaseline: "commit-c-delta-1",
			deltaUnion:    "commit-c-base",
			repoPath:      "/repo",
			changedPaths:  []string{"a.go"},
			hasRepoFact:   true,
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "c-base-keep", scopeID: scopeID, generationID: "gen-c-base",
			stableKey: "k-keep", docID: "doc:keep", repoID: repoID,
			sourceKind: searchdocs.SourceKindRepositoryFile, path: "keep.go", title: "keep",
			observedAt: baseTime,
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: "c-delta-a", scopeID: scopeID, generationID: "gen-c-delta-2",
			stableKey: "k-a", docID: "doc:a", repoID: repoID,
			sourceKind: searchdocs.SourceKindRepositoryFile, path: "a.go", title: "a v2",
			observedAt: baseTime.Add(time.Minute),
		})
		rows, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: scopeID, Limit: 20})
		if err != nil {
			t.Fatalf("ListActiveDocuments(chained) error = %v", err)
		}
		got := searchDocIDs(rows)
		sort.Strings(got)
		if want := []string{"doc:a", "doc:keep"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("chained ids = %v, want %v", got, want)
		}
	})

	t.Run("fail closed to delta rows when base is unavailable or scope mismatches", func(t *testing.T) {
		cases := []struct {
			name    string
			fixture searchDocDeltaFixture
			pruned  bool
		}{
			{"legacy delta without baseline", searchDocDeltaFixture{scopeID: "scope-search-legacy", baseGen: "gen-l-base", baseCommit: "c-l", baseStatus: "superseded", deltaGen: "gen-l-delta", hasRepoFact: true}, false},
			{"pruned superseded base", searchDocDeltaFixture{scopeID: "scope-search-pruned", baseGen: "gen-p-base", baseCommit: "c-p", baseStatus: "superseded", deltaGen: "gen-p-delta", deltaBaseline: "c-p", deltaUnion: "c-p", hasRepoFact: true}, true},
			{"missing delta repository fact", searchDocDeltaFixture{scopeID: "scope-search-mismatch", baseGen: "gen-m-base", baseCommit: "c-m", baseStatus: "superseded", deltaGen: "gen-m-delta", deltaBaseline: "c-m", deltaUnion: "c-m", hasRepoFact: false}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				seedSearchDocDeltaScope(ctx, t, sqlDB, tc.fixture)
				if tc.pruned {
					if _, err := sqlDB.ExecContext(ctx, `INSERT INTO generation_retention_events (event_id, scope_id_hash, generation_id_hash, scope_class, policy_scope, policy_revision, reason, pruned_at) VALUES ($1, $2, $3, 'repository', 'fleet', 'rev-1', 'superseded_window_expired', now())`,
						"event-"+tc.fixture.baseGen, generation.RetentionHashID("scope", tc.fixture.scopeID), generation.RetentionHashID("generation", tc.fixture.baseGen)); err != nil {
						t.Fatalf("insert retention event: %v", err)
					}
				}
				insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
					factID: tc.fixture.baseGen + "-keep", scopeID: tc.fixture.scopeID, generationID: tc.fixture.baseGen,
					stableKey: "k-base", docID: "doc:base-only", repoID: "r", sourceKind: searchdocs.SourceKindRepositoryFile, path: "keep.go", title: "base", observedAt: baseTime,
				})
				insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
					factID: tc.fixture.deltaGen + "-d", scopeID: tc.fixture.scopeID, generationID: tc.fixture.deltaGen,
					stableKey: "k-delta", docID: "doc:delta-only", repoID: "r", sourceKind: searchdocs.SourceKindRepositoryFile, path: "changed.go", title: "delta", observedAt: baseTime.Add(time.Minute),
				})
				rows, err := store.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: tc.fixture.scopeID, Limit: 20})
				if err != nil {
					t.Fatalf("ListActiveDocuments(%s) error = %v", tc.name, err)
				}
				if got, want := searchDocIDs(rows), []string{"doc:delta-only"}; !reflect.DeepEqual(got, want) {
					t.Fatalf("ids = %v, want delta-only %v", got, want)
				}
			})
		}
	})
}

type searchDocDeltaFixture struct {
	scopeID, baseGen, baseCommit, baseStatus      string
	deltaGen, deltaBaseline, deltaUnion, repoPath string
	changedPaths, deletedPaths                    []string
	hasRepoFact                                   bool
}

type searchDocSeed struct {
	factID, scopeID, generationID, stableKey string
	docID, repoID, path, title               string
	sourceKind                               searchdocs.SourceKind
	labels                                   []string
	observedAt                               time.Time
	tombstone                                bool
}

func seedSearchDocDeltaScope(ctx context.Context, t *testing.T, db *sql.DB, f searchDocDeltaFixture) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`, f.scopeID); err != nil {
		t.Fatalf("insert scope %s: %v", f.scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES ($1, $2, 'snapshot', false, $3, now() - interval '2 hours', now() - interval '2 hours', $4, now() - interval '2 hours', now() - interval '1 hour')`,
		f.baseGen, f.scopeID, f.baseCommit, f.baseStatus); err != nil {
		t.Fatalf("insert base generation %s: %v", f.baseGen, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'snapshot', true, NULLIF($3, ''), NULLIF($4, ''), now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`,
		f.deltaGen, f.scopeID, f.deltaBaseline, f.deltaUnion); err != nil {
		t.Fatalf("insert delta generation %s: %v", f.deltaGen, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		f.deltaGen, f.scopeID); err != nil {
		t.Fatalf("activate delta %s: %v", f.deltaGen, err)
	}
	if f.hasRepoFact {
		payload, err := json.Marshal(map[string]any{
			"path":                         f.repoPath,
			"delta_generation":             true,
			"delta_relative_paths":         f.changedPaths,
			"delta_deleted_relative_paths": f.deletedPaths,
		})
		if err != nil {
			t.Fatalf("marshal repository payload: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
   observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, now(), now(), false, $5::jsonb)`,
			f.deltaGen+":repo", f.scopeID, f.deltaGen, "repository:"+f.scopeID, string(payload),
		); err != nil {
			t.Fatalf("insert delta repository fact: %v", err)
		}
	}
}

func insertSearchDocFactLive(ctx context.Context, t *testing.T, db *sql.DB, seed searchDocSeed) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"reducer_domain": "eshu_search_document",
		"scope_id":       seed.scopeID,
		"generation_id":  seed.generationID,
		"content_hash":   "hash-" + seed.factID,
		"document_id":    seed.docID,
		"repo_id":        seed.repoID,
		"source_kind":    string(seed.sourceKind),
		"document": searchdocs.Document{
			ID:         seed.docID,
			RepoID:     seed.repoID,
			SourceKind: seed.sourceKind,
			Title:      seed.title,
			Path:       seed.path,
			Labels:     seed.labels,
			TruthScope: searchdocs.TruthScope{Level: searchdocs.TruthLevelDerived, Basis: searchdocs.TruthBasisContentIndex},
			Freshness:  searchdocs.Freshness{State: searchdocs.FreshnessFresh},
		},
	})
	if err != nil {
		t.Fatalf("marshal search doc payload: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
   observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'content_entities', $5, $6, $6, $7, $8::jsonb)`,
		seed.factID, seed.scopeID, seed.generationID, search.EshuSearchDocumentFactKind,
		seed.stableKey, seed.observedAt, seed.tombstone, string(payload),
	); err != nil {
		t.Fatalf("insert search doc fact %s: %v", seed.factID, err)
	}
}

func searchDocIDs(rows []search.EshuSearchDocumentRow) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.Document.ID)
	}
	return ids
}
