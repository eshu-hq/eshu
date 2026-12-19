// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// runCodeImportFileNullDomainFamilyParityLive proves (#13008) that on a
// pre-migration-524 unpartitioned fact_records table with unbackfilled
// domain_family IS NULL rows, ListScopeCodeImportFileFacts returns the exact
// same file-fact IDs and ordering as ListFactsByKind(..., ["file"]) across both
// single-page and paged tail-keys + PK hydration paths.
func runCodeImportFileNullDomainFamilyParityLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_TEST_DSN is not set")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "p13008null", func(context.Context, *sql.DB) error { return nil })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `
CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL,
    stable_fact_key TEXT NOT NULL,
    schema_version TEXT NOT NULL DEFAULT '1.0.0',
    collector_kind TEXT NOT NULL DEFAULT 'git',
    fencing_token BIGINT NOT NULL DEFAULT 0,
    source_confidence TEXT NOT NULL DEFAULT 'reported',
    source_system TEXT NOT NULL,
    source_fact_key TEXT NOT NULL,
    source_uri TEXT NULL,
    source_record_id TEXT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    domain_family TEXT NULL
)`); err != nil {
		t.Fatalf("create unpartitioned fact_records: %v", err)
	}

	const (
		scopeID = "git-repository-scope:repository:r_13008_null"
		genID   = "generation:13008:null"
	)
	baseTime := time.Date(2026, time.August, 2, 12, 0, 0, 0, time.UTC)
	insertRow := func(factID, factKind string, domainFamily any, observed time.Time, payload string) {
		t.Helper()
		const q = `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES ($1, $2, $3, $4, $1, 'git', $1, $5, $5, FALSE, $6::jsonb, $7)`
		if _, err := db.ExecContext(ctx, q, factID, scopeID, genID, factKind, observed, payload, domainFamily); err != nil {
			t.Fatalf("seed %s: %v", factID, err)
		}
	}

	insertRow("file-null-1", "file", nil, baseTime, `{"repo_id":"r_13008","relative_path":"src/a.go","language":"go","parsed_file_data":{"imports":[{"name":"github.com/acme/a"}],"functions":["drop"]}}`)
	insertRow("file-null-2", "file", nil, baseTime, `{"repo_id":"r_13008","relative_path":"package.json","parsed_file_data":{"variables":[{"config_kind":"dependency","name":"@acme/b"}]}}`)
	insertRow("file-code-3", "file", "code", baseTime.Add(time.Second), `{"repo_id":"r_13008","relative_path":"src/c.go","parsed_file_data":{"imports":[{"name":"github.com/acme/c"}]}}`)
	insertRow("file-null-4", "file", nil, baseTime.Add(2*time.Second), `{"relative_path":"broken.go","parsed_file_data":{},"keep":"verbatim"}`)
	insertRow("ce-null-ignored", "content_entity", nil, baseTime, `{"entity_type":"Function"}`)

	store := NewFactStore(SQLDB{DB: db})
	baseline, err := store.ListFactsByKind(ctx, scopeID, genID, []string{"file"})
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v", err)
	}
	full, err := store.ListScopeCodeImportFileFacts(ctx, scopeID, genID)
	if err != nil {
		t.Fatalf("ListScopeCodeImportFileFacts() error = %v", err)
	}
	paged, err := store.listScopeCodeImportFileFactsWithPageSize(ctx, scopeID, genID, 2)
	if err != nil {
		t.Fatalf("paged ListScopeCodeImportFileFacts() error = %v", err)
	}
	ids := func(envs []facts.Envelope) []string {
		out := make([]string, 0, len(envs))
		for _, env := range envs {
			out = append(out, env.FactID)
		}
		return out
	}
	wantIDs := []string{"file-null-1", "file-null-2", "file-code-3", "file-null-4"}
	// ListFactsByKind now prunes to domain_family IN ('code') (#13040), so it
	// sees only the non-NULL code row while ListScopeCodeImportFileFacts still
	// preserves NULL-family rows on pre-524 schemas.
	if !slices.Equal(ids(baseline), []string{"file-code-3"}) || !slices.Equal(ids(full), wantIDs) || !slices.Equal(ids(paged), wantIDs) {
		t.Fatalf("IDs mismatch: baseline=%v (want [file-code-3]) full=%v paged=%v want=%v", ids(baseline), ids(full), ids(paged), wantIDs)
	}
	if paged[3].Payload["keep"] != "verbatim" {
		t.Fatalf("file-null-4 malformed payload not preserved verbatim: %#v", paged[3].Payload)
	}
	if pfd, _ := paged[1].Payload["parsed_file_data"].(map[string]any); pfd["variables"] == nil {
		t.Fatalf("file-null-2 manifest variables dropped: %#v", paged[1].Payload)
	}
}
