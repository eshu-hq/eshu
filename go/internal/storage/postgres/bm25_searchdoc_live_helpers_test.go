// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Test helpers shared with the search leaf's external tests before the
// extraction: the root changed-since live proofs still seed search documents.

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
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
