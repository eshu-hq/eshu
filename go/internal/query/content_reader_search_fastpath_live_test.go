// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12314 disposable PostgreSQL 18 proof of ContentReader.SearchFilesGrouped, ingestion_scopes repo_name enrichment, QueryExecModeExec on groupedScopedSQL, and live HTTP ContentHandler scoped authz enforcement across normal, whitespace, and partial-empty selectors
//eshu:readiness:env ESHU_CONTENT_SEARCH_PROOF_DISPOSABLE ESHU_CONTENT_SEARCH_PROOF_DSN

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openContentReaderFastPathLiveFixture(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_CONTENT_SEARCH_PROOF_DSN"),
		os.Getenv("ESHU_CONTENT_SEARCH_PROOF_DISPOSABLE"),
		3*time.Minute,
	)
	postgresproof.InstallTrigramExtension(ctx, t, db)
	statements := []string{
		`CREATE TABLE content_files (
			repo_id text NOT NULL,
			relative_path text NOT NULL,
			commit_sha text,
			content text NOT NULL,
			content_lower text GENERATED ALWAYS AS (lower(content)) STORED,
			content_hash text NOT NULL,
			line_count integer NOT NULL,
			language text,
			artifact_type text,
			PRIMARY KEY (repo_id, relative_path)
		)`,
		`CREATE TABLE ingestion_scopes (
			scope_id text PRIMARY KEY,
			scope_kind text NOT NULL,
			payload jsonb NOT NULL
		)`,
		`CREATE FUNCTION eshu_require_content_substring_indexes_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
		`CREATE FUNCTION eshu_require_content_lower_trgm_index_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, payload) VALUES
			('scope-a', 'repository', '{"repo_id":"repo-a","name":"alpha-service","repo_slug":"org/alpha-service"}'),
			('scope-b', 'repository', '{"repo_id":"repo-b","name":"beta-secret","repo_slug":"org/beta-secret"}'),
			('scope-org-decoy', 'organization', '{"repo_id":"repo-a","name":"wrong-org-decoy"}')`,
		`INSERT INTO content_files (repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type) VALUES
			('repo-a', 'main.go', 'sha1', 'package main // terraform shared_needle', 'ha1', 1, 'go', 'source'),
			('repo-b', 'one.go', 'sha2', 'package b // terraform shared_needle', 'hb1', 1, 'go', 'source'),
			('repo-b', 'two.go', 'sha3', 'package b2 // terraform shared_needle', 'hb2', 1, 'go', 'source'),
			('repo-c', 'uncatalogued.go', 'sha4', 'package c // terraform shared_needle', 'hc1', 1, 'go', 'source')`,
		`CREATE INDEX content_files_content_trgm_idx ON content_files USING gin (content gin_trgm_ops)`,
		`CREATE INDEX content_files_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops)`,
		`VACUUM ANALYZE content_files`,
		`VACUUM ANALYZE ingestion_scopes`,
	}
	for _, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed content reader fast-path live fixture: %v\n%s", err, stmt)
		}
	}
	return ctx, db
}

func TestContentReaderGroupedAndAuthzFastPathLive(t *testing.T) {
	ctx, db := openContentReaderFastPathLiveFixture(t)
	db.SetMaxOpenConns(1)

	reader := NewContentReaderWithReadStore(postgres.NewSQLReadStore(db)).WithUnscopedSearch(5*time.Second, nil)

	// 1. Unscoped grouped enriches repo_name strictly from ingestion_scopes (scope_kind='repository').
	unscopedPage, err := reader.SearchFilesGrouped(ctx, nil, "terraform", 50, 0, 0)
	if err != nil {
		t.Fatalf("SearchFilesGrouped(unscoped) error = %v", err)
	}
	if len(unscopedPage.Groups) != 3 {
		t.Fatalf("unscoped groups = %+v, want 3 buckets", unscopedPage.Groups)
	}
	if unscopedPage.Groups[0].RepoID != "repo-b" || unscopedPage.Groups[0].RepoName != "beta-secret" || unscopedPage.Groups[0].MatchCount != 2 {
		t.Fatalf("group[0] = %+v, want repo-b (beta-secret, 2)", unscopedPage.Groups[0])
	}
	if unscopedPage.Groups[1].RepoID != "repo-a" || unscopedPage.Groups[1].RepoName != "alpha-service" || unscopedPage.Groups[1].MatchCount != 1 {
		t.Fatalf("group[1] = %+v, want repo-a (alpha-service, 1)", unscopedPage.Groups[1])
	}
	if unscopedPage.Groups[2].RepoID != "repo-c" || unscopedPage.Groups[2].RepoName != "" || unscopedPage.Groups[2].MatchCount != 1 {
		t.Fatalf("group[2] = %+v, want repo-c (empty repo_name, 1)", unscopedPage.Groups[2])
	}

	// 2. Scoped SearchFilesGrouped isolates to repo-a and uses pgx.QueryExecModeExec (0 prepared statements).
	for i := range 7 {
		scopedPage, err := reader.SearchFilesGrouped(ctx, []string{"repo-a"}, "terraform", 50, 0, 0)
		if err != nil {
			t.Fatalf("call %d: SearchFilesGrouped(scoped) error = %v", i+1, err)
		}
		if len(scopedPage.Groups) != 1 || scopedPage.Groups[0].RepoID != "repo-a" || scopedPage.Groups[0].RepoName != "alpha-service" {
			t.Fatalf("call %d: scoped groups = %+v, want only repo-a", i+1, scopedPage.Groups)
		}
	}
	var preparedGrouped int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE '%GROUP BY ' || 'repo_id%'`).Scan(&preparedGrouped); err != nil {
		t.Fatalf("inspect pg_prepared_statements: %v", err)
	}
	if preparedGrouped != 0 {
		t.Fatalf("groupedScopedSQL created %d named prepared statements, want 0 (QueryExecModeExec)", preparedGrouped)
	}
	var controlCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM content_files`).Scan(&controlCount); err != nil {
		t.Fatalf("cached control query: %v", err)
	}
	var preparedControl int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE '%content_files%'`).Scan(&preparedControl); err != nil {
		t.Fatalf("inspect cached control prepared statements: %v", err)
	}
	if preparedControl == 0 {
		t.Fatal("cached control query left 0 prepared statements; pg_prepared_statements introspection not active")
	}

	// 3. Live HTTP ContentHandler authz matrix over PostgreSQL 18:
	// normal omitted grant, repo_id=" ", repo_ids=[""], repo_ids=["repo-a",""].
	handler := &contentread.ContentHandler{Content: reader, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	scopedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	for _, selectorExtra := range []string{
		"",
		`,"repo_id":" "`,
		`,"repo_ids":[""]`,
		`,"repo_ids":["repo-a",""]`,
	} {
		for _, mode := range []string{"ordered", "unordered", "grouped"} {
			var body string
			switch mode {
			case "ordered":
				body = fmt.Sprintf(`{"query":"shared_needle"%s}`, selectorExtra)
			case "unordered":
				body = fmt.Sprintf(`{"query":"shared_needle","order":"unordered"%s}`, selectorExtra)
			case "grouped":
				body = fmt.Sprintf(`{"query":"shared_needle","group_by":"repo_id"%s}`, selectorExtra)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", bytes.NewBufferString(body)).WithContext(scopedCtx)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s (%s): status = %d, body = %s", mode, selectorExtra, rec.Code, rec.Body.String())
			}
			respText := rec.Body.String()
			for _, forbidden := range []string{"repo-b", "repo-c", "beta-secret", "uncatalogued.go"} {
				if strings.Contains(respText, forbidden) {
					t.Fatalf("%s (%s): cross-tenant leak %q in response: %s", mode, selectorExtra, forbidden, respText)
				}
			}
			if !strings.Contains(respText, "repo-a") {
				t.Fatalf("%s (%s): missing authorized repo-a in response: %s", mode, selectorExtra, respText)
			}
			var raw map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			data := raw["data"].(map[string]any)
			if mode == "unordered" && data["order"] == "unordered" {
				t.Fatalf("scoped unordered request echoed order=unordered: %s", respText)
			}
		}
	}

	// 4. Unscoped HTTP contract checks on live PG18:
	// - completed limit+1 order="unordered" must not emit candidate_budget_exceeded
	// - completed unscoped group_by="repo_id" emits documents_not_searched=0 / exact
	reqUnord := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search",
		bytes.NewBufferString(`{"query":"shared_needle","order":"unordered","limit":1}`)).WithContext(ctx)
	reqUnord.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recUnord := httptest.NewRecorder()
	mux.ServeHTTP(recUnord, reqUnord)
	if recUnord.Code != http.StatusOK {
		t.Fatalf("unscoped unordered status = %d, body = %s", recUnord.Code, recUnord.Body.String())
	}
	var unordEnv map[string]any
	if err := json.Unmarshal(recUnord.Body.Bytes(), &unordEnv); err != nil {
		t.Fatalf("decode unordEnv: %v", err)
	}
	unordTruth := unordEnv["truth"].(map[string]any)
	if unordTruth["level"] != "partial" || unordTruth["truncated"] != true || unordTruth["reason"] == "candidate_budget_exceeded" {
		t.Fatalf("completed limit+1 unordered truth = %+v", unordTruth)
	}

	reqGrouped := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search",
		bytes.NewBufferString(`{"query":"shared_needle","group_by":"repo_id"}`)).WithContext(ctx)
	reqGrouped.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recGrouped := httptest.NewRecorder()
	mux.ServeHTTP(recGrouped, reqGrouped)
	if recGrouped.Code != http.StatusOK {
		t.Fatalf("unscoped grouped status = %d, body = %s", recGrouped.Code, recGrouped.Body.String())
	}
	var grpEnv map[string]any
	if err := json.Unmarshal(recGrouped.Body.Bytes(), &grpEnv); err != nil {
		t.Fatalf("decode grpEnv: %v", err)
	}
	grpData := grpEnv["data"].(map[string]any)
	if grpData["documents_not_searched"] != float64(0) || grpData["documents_not_searched_state"] != "exact" {
		t.Fatalf("unscoped grouped exact data = %+v, want documents_not_searched=0 and state=exact", grpData)
	}
}
