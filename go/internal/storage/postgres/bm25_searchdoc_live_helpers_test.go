// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Test helpers shared with the search leaf's external tests before the
// extraction: the root changed-since and generation-retention live proofs
// still seed search documents and run the BM25 test reader, so their copies
// stay here until those proofs move to the owning leaves.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
)

type searchDocSeed struct {
	factID, scopeID, generationID, stableKey string
	docID, repoID, path, title               string
	sourceKind                               searchdocs.SourceKind
	labels                                   []string
	observedAt                               time.Time
	tombstone                                bool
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

func searchIndexDocumentFixture(id string, repoID string, title string) searchdocs.Document {
	return searchdocs.Document{
		ID:          id,
		RepoID:      repoID,
		SourceKind:  searchdocs.SourceKindRuntimeSummary,
		Title:       title,
		Path:        "docs/runbook.md",
		ContextText: "payment runbook escalation",
		UpdatedAt:   time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC),
		TruthScope: searchdocs.TruthScope{
			Level: searchdocs.TruthLevelDerived,
			Basis: searchdocs.TruthBasisReadModel,
		},
		Freshness:   searchdocs.Freshness{State: searchdocs.FreshnessFresh},
		AccessScope: searchdocs.AccessScope{RepoID: repoID},
		GraphHandles: []searchdocs.GraphHandle{
			{Kind: "repository", ID: repoID},
			{Kind: "service", ID: "svc-payments"},
		},
	}
}

const (
	bm25AnchorRepo        = "repo"
	bm25AnchorService     = "service"
	bm25AnchorWorkload    = "workload"
	bm25AnchorEnvironment = "environment"
)

const bm25TestStatsQuery = `
WITH active_generation AS (
    SELECT active_generation_id AS generation_id
    FROM ingestion_scopes
    WHERE scope_id = $1
      AND active_generation_id IS NOT NULL
)
SELECT stats.document_count
FROM eshu_search_index_stats stats
JOIN active_generation active ON active.generation_id = stats.generation_id
WHERE stats.scope_id = $1
`

type bm25TestSearch struct {
	ScopeID     string
	RepoID      string
	Query       string
	AnchorKind  string
	AnchorID    string
	SourceKinds []searchdocs.SourceKind
	Languages   []string
	Limit       int
}

type bm25TestCandidate struct {
	Document searchdocs.Document
	Score    float64
}

type bm25TestSearchResult struct {
	Candidates           []bm25TestCandidate
	IndexedDocumentCount int
}

func sortedBM25TestTerms(counts map[string]int) ([]string, []string) {
	terms := make([]string, 0, len(counts))
	for term := range counts {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	termKeys := make([]string, 0, len(terms))
	for _, term := range terms {
		termKeys = append(termKeys, searchdocs.TermKey(term))
	}
	return terms, termKeys
}

func buildBM25TestQuery(search bm25TestSearch, terms []string, termKeys []string) (string, []any) {
	limit := search.Limit
	if limit <= 0 {
		limit = 100
	}
	args := []any{search.ScopeID, terms, termKeys, search.RepoID, int64(limit)}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}

	simplifiedRepoAnchor := search.AnchorKind == bm25AnchorRepo &&
		search.AnchorID != "" &&
		search.AnchorID == search.RepoID

	conditions := []string{"d.repo_id = $4"}
	var handlePredicateEmitted bool
	switch search.AnchorKind {
	case bm25AnchorRepo:
		if !simplifiedRepoAnchor {
			conditions = append(conditions, bm25TestHandlePredicate(addArg, "repository", search.AnchorID, true))
			handlePredicateEmitted = true
		}
	case bm25AnchorService:
		conditions = append(conditions, bm25TestHandlePredicate(addArg, "service", search.AnchorID, false))
		handlePredicateEmitted = true
	case bm25AnchorWorkload:
		conditions = append(conditions, bm25TestHandlePredicate(addArg, "workload", search.AnchorID, false))
		handlePredicateEmitted = true
	case bm25AnchorEnvironment:
		conditions = append(conditions, bm25TestHandlePredicate(addArg, "environment", search.AnchorID, false))
		handlePredicateEmitted = true
	}

	var hasSourceKindFilter bool
	if len(search.SourceKinds) > 0 {
		kinds := make([]string, 0, len(search.SourceKinds))
		for _, kind := range search.SourceKinds {
			if trimmed := strings.TrimSpace(string(kind)); trimmed != "" {
				kinds = append(kinds, trimmed)
			}
		}
		if len(kinds) > 0 {
			conditions = append(conditions, "d.source_kind = ANY("+addArg(kinds)+"::text[])")
			hasSourceKindFilter = true
		}
	}

	var hasLanguageFilter bool
	if len(search.Languages) > 0 {
		langs := make([]string, 0, len(search.Languages))
		for _, lang := range search.Languages {
			if trimmed := strings.TrimSpace(lang); trimmed != "" {
				langs = append(langs, "language:"+trimmed)
			}
		}
		if len(langs) > 0 {
			labels := "CASE WHEN jsonb_typeof(d.document->'Labels') = 'array' THEN d.document->'Labels' ELSE '[]'::jsonb END"
			conditions = append(conditions, "EXISTS (SELECT 1 FROM jsonb_array_elements_text("+labels+") AS lbl WHERE lbl = ANY("+addArg(langs)+"::text[]))")
			hasLanguageFilter = true
		}
	}

	needsDocumentFilter := handlePredicateEmitted || hasLanguageFilter
	lateralColumns := "d.scope_id, d.generation_id, d.document_id, d.repo_id, d.document_length"
	if hasSourceKindFilter {
		lateralColumns += ", d.source_kind"
	}
	if needsDocumentFilter {
		lateralColumns += ", d.document"
	}

	var builder strings.Builder
	builder.WriteString(`
WITH active_generation AS (
    SELECT active_generation_id AS generation_id
    FROM ingestion_scopes
    WHERE scope_id = $1
      AND active_generation_id IS NOT NULL
),
query_terms AS (
    SELECT term, term_key
    FROM unnest($2::text[], $3::text[]) AS q(term, term_key)
),
matched_terms AS MATERIALIZED (
    SELECT t.scope_id, t.generation_id, t.document_id, t.term_key, t.term, t.term_frequency
    FROM eshu_search_index_terms t
    JOIN active_generation active ON active.generation_id = t.generation_id
    JOIN query_terms q ON q.term_key = t.term_key AND q.term = t.term
    WHERE t.scope_id = $1
),
document_frequency AS MATERIALIZED (
    SELECT t.term_key, t.term, count(*)::float8 AS doc_frequency
    FROM matched_terms t
    GROUP BY t.term_key, t.term
),
search_stats AS MATERIALIZED (
    SELECT stats.document_count, stats.average_document_length
    FROM eshu_search_index_stats stats
    JOIN active_generation active ON active.generation_id = stats.generation_id
    WHERE stats.scope_id = $1
),
scored AS (
    SELECT
        d.scope_id,
        d.generation_id,
        d.document_id,
        stats.document_count,
        SUM(
            LN(1 + ((stats.document_count::float8 - df.doc_frequency + 0.5) / (df.doc_frequency + 0.5))) *
            ((t.term_frequency::float8 * 2.2) /
             (t.term_frequency::float8 + 1.2 * (0.25 + 0.75 * (d.document_length::float8 / NULLIF(stats.average_document_length, 0)))))
            ORDER BY t.term_key, t.term
        ) AS score
    FROM matched_terms t
    JOIN document_frequency df ON df.term_key = t.term_key AND df.term = t.term
    JOIN LATERAL (
        SELECT ` + lateralColumns + `
        FROM eshu_search_index_documents d
        WHERE d.scope_id = t.scope_id
          AND d.generation_id = t.generation_id
          AND d.document_id = t.document_id
        LIMIT 1
    ) d ON true
    CROSS JOIN search_stats stats
    WHERE `)
	builder.WriteString(strings.Join(conditions, "\n      AND "))
	builder.WriteString(`
    GROUP BY d.scope_id, d.generation_id, d.document_id, stats.document_count
),
top_hits AS (
    SELECT * FROM scored
    WHERE score > 0
    ORDER BY score DESC, document_id ASC
    LIMIT $5
)
SELECT d.document, hits.score, hits.document_count
FROM top_hits hits
JOIN eshu_search_index_documents d
  ON d.scope_id = hits.scope_id
 AND d.generation_id = hits.generation_id
 AND d.document_id = hits.document_id
ORDER BY hits.score DESC, hits.document_id ASC
`)
	return builder.String(), args
}

func bm25TestHandlePredicate(addArg func(any) string, kind string, id string, allowDirectRepo bool) string {
	kindArg := addArg(kind)
	idArg := addArg(id)
	exists := fmt.Sprintf(`EXISTS (
        SELECT 1
        FROM jsonb_array_elements(d.document->'GraphHandles') AS handle
        WHERE handle->>'Kind' = %s
          AND handle->>'ID' = %s
    )`, kindArg, idArg)
	if allowDirectRepo {
		return "(d.repo_id = " + idArg + " OR " + exists + ")"
	}
	return exists
}

func runBM25TestSearch(
	ctx context.Context,
	queryer db.Queryer,
	search bm25TestSearch,
) (bm25TestSearchResult, error) {
	if queryer == nil {
		return bm25TestSearchResult{}, errors.New("bm25 test queryer is required")
	}
	search.ScopeID = strings.TrimSpace(search.ScopeID)
	search.RepoID = strings.TrimSpace(search.RepoID)
	search.Query = strings.TrimSpace(search.Query)
	search.AnchorID = strings.TrimSpace(search.AnchorID)
	if search.Limit <= 0 {
		search.Limit = 100
	}

	var result bm25TestSearchResult
	statsRows, err := queryer.QueryContext(ctx, bm25TestStatsQuery, search.ScopeID)
	if err != nil {
		return bm25TestSearchResult{}, fmt.Errorf("load bm25 test stats: %w", err)
	}
	if statsRows.Next() {
		var documentCount int64
		if err := statsRows.Scan(&documentCount); err != nil {
			_ = statsRows.Close()
			return bm25TestSearchResult{}, fmt.Errorf("scan bm25 test stats: %w", err)
		}
		result.IndexedDocumentCount = int(documentCount)
	}
	if err := statsRows.Err(); err != nil {
		_ = statsRows.Close()
		return bm25TestSearchResult{}, fmt.Errorf("iterate bm25 test stats: %w", err)
	}
	_ = statsRows.Close()

	terms, termKeys := sortedBM25TestTerms(searchdocs.QueryTerms(search.Query))
	if len(terms) == 0 {
		return result, nil
	}

	query, args := buildBM25TestQuery(search, terms, termKeys)
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return bm25TestSearchResult{}, fmt.Errorf("search bm25 test index: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var payload []byte
		var score float64
		var documentCount int64
		if err := rows.Scan(&payload, &score, &documentCount); err != nil {
			return bm25TestSearchResult{}, fmt.Errorf("scan bm25 test result: %w", err)
		}
		var doc searchdocs.Document
		if err := json.Unmarshal(payload, &doc); err != nil {
			return bm25TestSearchResult{}, fmt.Errorf("decode bm25 test document: %w", err)
		}
		result.IndexedDocumentCount = int(documentCount)
		result.Candidates = append(result.Candidates, bm25TestCandidate{
			Document: doc,
			Score:    score,
		})
	}
	if err := rows.Err(); err != nil {
		return bm25TestSearchResult{}, fmt.Errorf("iterate bm25 test results: %w", err)
	}
	return result, nil
}
