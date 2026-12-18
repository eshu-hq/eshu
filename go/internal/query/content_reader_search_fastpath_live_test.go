// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func contentSearchFastPathLiveDSN() (string, string) {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_CONTENT_SEARCH_PROOF_DSN")); dsn != "" {
		return dsn, strings.TrimSpace(os.Getenv("ESHU_CONTENT_SEARCH_PROOF_DISPOSABLE"))
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN")),
		strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"))
}

func openFastPathProofDB(t *testing.T, statements []string) (context.Context, *sql.DB) {
	t.Helper()
	dsn, optIn := contentSearchFastPathLiveDSN()
	ctx, db := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 3*time.Minute)
	postgresproof.InstallTrigramExtension(ctx, t, db)
	base := []string{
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
	}
	for _, stmt := range append(base, statements...) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed fast-path live fixture: %v\n%s", err, stmt)
		}
	}
	return ctx, db
}

func openContentReaderFastPathLiveFixture(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	return openFastPathProofDB(t, []string{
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
		`CREATE INDEX content_files_source_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops) WHERE ` + migrations.ContentFilesSourceOnlyPredicateSQL("") + ``,
		`VACUUM ANALYZE content_files`,
		`VACUUM ANALYZE ingestion_scopes`,
	})
}

func openUnscopedFastPathLiveFixture(t *testing.T, withHeavyDoc bool) (context.Context, *sql.DB) {
	t.Helper()
	var statements []string
	if withHeavyDoc {
		statements = append(statements,
			`INSERT INTO content_files (repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type)
			 VALUES ('repo-000', 'src/heavy-00.go', 'sha',
			         repeat('hexp xpr pro rob obe ', 400000) || 'hexprobe',
			         'heavy-00', 1, 'go', 'source')`,
			`INSERT INTO content_files (repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type)
			 VALUES ('repo-001', 'src/heavy-01.go', 'sha',
			         repeat('hexp xpr pro rob obe ', 400000) || 'hexprobe',
			         'heavy-01', 1, 'go', 'source')`,
		)
	}
	statements = append(statements,
		`INSERT INTO content_files
			(repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type)
			SELECT 'repo-' || lpad((g % 40)::text, 3, '0'),
			       'src/file-' || lpad(g::text, 6, '0') || '.go',
			       'sha',
			       (SELECT string_agg(md5(g::text || ':' || k::text), ' ') FROM generate_series(1, 32) k)
			         || CASE WHEN (g % 40) < 10 AND (g / 40) <= (10 - (g % 40)) THEN ' terraform_marker' ELSE '' END
			         || CASE WHEN g IN (100, 140) THEN ' duckdb_100%' ELSE '' END
			         || CASE WHEN g = 180 THEN ' duckdbX100Y' ELSE '' END
			         || CASE WHEN g = 220 THEN ' duckdb\path' ELSE '' END
			         || CASE WHEN g = 260 THEN ' duckdbZpath' ELSE '' END
			         || CASE WHEN g IN (300, 340, 380) THEN ' zz' ELSE '' END,
			       md5(g::text), 1, 'go', 'source'
			FROM generate_series(1, 4000) g`,
		`CREATE INDEX content_files_content_trgm_idx ON content_files USING gin (content gin_trgm_ops)`,
		`CREATE INDEX content_files_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops)`,
		`CREATE INDEX content_files_source_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops) WHERE `+migrations.ContentFilesSourceOnlyPredicateSQL("")+``,
		`VACUUM ANALYZE content_files`,
	)
	return openFastPathProofDB(t, statements)
}

type fastPathExplainNode struct {
	NodeType  string                `json:"Node Type"`
	IndexName string                `json:"Index Name"`
	Plans     []fastPathExplainNode `json:"Plans"`
}

func (n fastPathExplainNode) walk(visit func(fastPathExplainNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

func explainFastPathPlan(t *testing.T, ctx context.Context, db *sql.DB, stmt string, args ...any) (fastPathExplainNode, string) {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, unscoped.FastPathStatements().DisableIndexScan); err != nil {
		t.Fatalf("disable indexscan: %v", err)
	}
	var raw string
	if err := tx.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) "+stmt, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var plans []struct {
		Plan fastPathExplainNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode explain JSON: %v; raw=%s", err, raw)
	}
	return plans[0].Plan, raw
}

func collectFastPathNodes(plan fastPathExplainNode) []string {
	var out []string
	plan.walk(func(n fastPathExplainNode) {
		out = append(out, n.NodeType+"/"+n.IndexName)
	})
	return out
}

func assertFastPathSessionCleanLive(t *testing.T, ctx context.Context, db *sql.DB, stage string) {
	t.Helper()
	var indexScan, timeout string
	if err := db.QueryRowContext(ctx, `SELECT current_setting('enable_indexscan'), current_setting('statement_timeout')`).Scan(&indexScan, &timeout); err != nil {
		t.Fatalf("%s: inspect session settings: %v", stage, err)
	}
	if indexScan != "on" || timeout != "0" {
		t.Fatalf("%s: session leaked settings enable_indexscan=%q statement_timeout=%q, want on / 0", stage, indexScan, timeout)
	}
}

func TestContentReaderGroupedAndAuthzFastPathLive(t *testing.T) {
	t.Run("grouped_repo_names_prepared_and_authz", func(t *testing.T) {
		ctx, db := openContentReaderFastPathLiveFixture(t)
		db.SetMaxOpenConns(1)
		reader := NewContentReaderWithReadStore(postgres.NewSQLReadStore(db)).WithUnscopedSearch(5*time.Second, nil)

		unscopedPage, err := reader.SearchFilesGrouped(ctx, nil, "terraform", 50, 0, 0, false, "", "")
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

		for i := range 7 {
			scopedPage, err := reader.SearchFilesGrouped(ctx, []string{"repo-a"}, "terraform", 50, 0, 0, false, "", "")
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
		var controlCount, preparedControl int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM content_files`).Scan(&controlCount); err != nil {
			t.Fatalf("cached control query: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE '%content_files%'`).Scan(&preparedControl); err != nil {
			t.Fatalf("inspect cached control prepared statements: %v", err)
		}
		if preparedControl == 0 {
			t.Fatal("cached control query left 0 prepared statements; pg_prepared_statements introspection not active")
		}

		handler := &contentread.ContentHandler{Content: reader, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		handler.Mount(mux)

		scopedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
			Mode: auth.AuthModeScoped, TenantID: "tenant-a", WorkspaceID: "workspace-a", AllowedRepositoryIDs: []string{"repo-a"},
		})
		for _, selectorExtra := range []string{"", `,"repo_id":" "`, `,"repo_ids":[""]`, `,"repo_ids":["repo-a",""]`} {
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
	})

	t.Run("plans_ordering_and_literal_escape", func(t *testing.T) {
		ctx, db := openUnscopedFastPathLiveFixture(t, false)
		stmts := unscoped.FastPathStatements()

		groupedPlan, groupedRaw := explainFastPathPlan(t, ctx, db, stmts.GroupedFirst, querycontract.EscapeLikeLiteral("terraform"), int64(51), int64(0), "", "")
		groupedNodes := strings.Join(collectFastPathNodes(groupedPlan), " ")
		t.Logf("GroupedFirst EXPLAIN nodes: %s", groupedNodes)
		if !strings.Contains(groupedNodes, "Bitmap Index Scan/content_files_source_content_lower_trgm_idx") && !strings.Contains(groupedNodes, "Bitmap Index Scan/content_files_content_lower_trgm_idx") {
			t.Fatalf("GroupedFirst plan missing a content_lower trigram bitmap: %s\n%s", groupedNodes, groupedRaw)
		}
		if strings.Contains(groupedNodes, "Seq Scan") {
			t.Fatalf("GroupedFirst plan fell back to Seq Scan: %s", groupedNodes)
		}

		unorderedPlan, unorderedRaw := explainFastPathPlan(t, ctx, db, stmts.UnorderedFirst, querycontract.EscapeLikeLiteral("terraform"), int64(51), "", "")
		unorderedNodes := strings.Join(collectFastPathNodes(unorderedPlan), " ")
		t.Logf("UnorderedFirst EXPLAIN nodes: %s", unorderedNodes)
		if !strings.Contains(unorderedNodes, "Bitmap Index Scan/content_files_source_content_lower_trgm_idx") && !strings.Contains(unorderedNodes, "Bitmap Index Scan/content_files_content_lower_trgm_idx") {
			t.Fatalf("UnorderedFirst plan missing a content_lower trigram bitmap: %s\n%s", unorderedNodes, unorderedRaw)
		}
		for _, banned := range []string{"Seq Scan", "Sort/"} {
			if strings.Contains(unorderedNodes, banned) {
				t.Fatalf("UnorderedFirst plan contains forbidden %q: %s\n%s", banned, unorderedNodes, unorderedRaw)
			}
		}

		searcher := &unscoped.Searcher{
			Store: postgres.NewSQLReadStore(db), Budget: 5 * time.Second, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		rows, err := db.QueryContext(ctx, `
			SELECT repo_id, count(*)::bigint
			FROM content_files
			WHERE content ILIKE '%terraform%'
			GROUP BY repo_id
			ORDER BY count(*) DESC, repo_id ASC`)
		if err != nil {
			t.Fatalf("grouped oracle: %v", err)
		}
		var wantGroups []querycontract.RepoContentMatchGroup
		for rows.Next() {
			var g querycontract.RepoContentMatchGroup
			if err := rows.Scan(&g.RepoID, &g.MatchCount); err != nil {
				t.Fatalf("scan grouped oracle: %v", err)
			}
			wantGroups = append(wantGroups, g)
		}
		_ = rows.Close()
		if len(wantGroups) < 5 {
			t.Fatalf("fixture produced %d groups, want at least 5", len(wantGroups))
		}

		page1, err := searcher.SearchGrouped(ctx, "TERRAFORM", 3, 0)
		if err != nil || !page1.More || page1.Partial != nil || page1.DocumentsNotSearched != 0 {
			t.Fatalf("page1 = (%+v, %v), want More=true Partial=nil DocumentsNotSearched=0", page1, err)
		}
		if fmt.Sprint(page1.Groups) != fmt.Sprint(wantGroups[:3]) {
			t.Fatalf("page1 groups = %+v, want %+v", page1.Groups, wantGroups[:3])
		}
		page2, err := searcher.SearchGrouped(ctx, "terraform", 3, 3)
		if err != nil || len(page2.Groups) != 3 || fmt.Sprint(page2.Groups) != fmt.Sprint(wantGroups[3:6]) {
			t.Fatalf("page2 = (%+v, %v), want %+v", page2, err, wantGroups[3:6])
		}

		pctPage, err := searcher.SearchGrouped(ctx, "duckdb_100%", 50, 0)
		if err != nil {
			t.Fatalf("SearchGrouped(duckdb_100%%) error = %v", err)
		}
		var pctTotal int64
		for _, g := range pctPage.Groups {
			pctTotal += g.MatchCount
		}
		if pctTotal != 2 {
			t.Fatalf("literal %%/_ match total = %d, want 2; groups=%+v", pctTotal, pctPage.Groups)
		}

		bsPage, err := searcher.SearchGrouped(ctx, `duckdb\path`, 50, 0)
		if err != nil {
			t.Fatalf("SearchGrouped(backslash) error = %v", err)
		}
		var bsTotal int64
		for _, g := range bsPage.Groups {
			bsTotal += g.MatchCount
		}
		if bsTotal != 1 {
			t.Fatalf("literal backslash match total = %d, want 1; groups=%+v", bsTotal, bsPage.Groups)
		}

		exhausted, err := searcher.SearchUnordered(ctx, "terraform", 500)
		if err != nil || exhausted.More || exhausted.Partial != nil || exhausted.DocumentsNotSearched != 0 {
			t.Fatalf("exhausted = (%+v, %v), want More=false Partial=nil DocumentsNotSearched=0", exhausted, err)
		}
		earlyStop, err := searcher.SearchUnordered(ctx, "terraform", 5)
		if err != nil || !earlyStop.More || len(earlyStop.Files) != 5 || earlyStop.Partial != nil || earlyStop.DocumentsNotSearched != -1 {
			t.Fatalf("earlyStop = (%+v, %v), want More=true 5 files Partial=nil DocumentsNotSearched=-1", earlyStop, err)
		}
		noTrigram, err := searcher.SearchUnordered(ctx, "zz", 50)
		if err != nil || len(noTrigram.Files) != 3 || noTrigram.More || noTrigram.DocumentsNotSearched != 0 {
			t.Fatalf("noTrigram = (%+v, %v), want 3 exact rows", noTrigram, err)
		}
	})

	// The heavy documents are oversized blobs the default source-only fast
	// paths now exclude (#12975), so this timeout proof runs the
	// include_lockfiles full-index variants that still detoast them.
	t.Run("savepoint_timeout_recovery", func(t *testing.T) {
		ctx, db := openUnscopedFastPathLiveFixture(t, true)
		db.SetMaxOpenConns(1)
		shortSearcher := &unscoped.Searcher{
			Store: postgres.NewSQLReadStore(db), Budget: 1 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}

		groupedPartial, err := shortSearcher.SearchGroupedWithOptions(ctx, "hexprobe", 50, 0, unscoped.SearchOptions{IncludeLockfiles: true})
		if err != nil {
			t.Fatalf("SearchGrouped(timeout) error = %v", err)
		}
		if groupedPartial.Partial == nil || groupedPartial.DocumentsNotSearched != -1 {
			t.Fatalf("SearchGrouped(timeout) = %+v, want Partial != nil and DocumentsNotSearched=-1", groupedPartial)
		}
		if groupedPartial.Partial.Reason != querycontract.SearchPartialCandidateBudgetExceeded &&
			groupedPartial.Partial.Reason != querycontract.SearchPartialBudgetExceededOnLargeDocument {
			t.Fatalf("unexpected grouped partial reason %q", groupedPartial.Partial.Reason)
		}
		assertFastPathSessionCleanLive(t, ctx, db, "after SearchGrouped 57014")

		unorderedPartial, err := shortSearcher.SearchUnorderedWithOptions(ctx, "hexprobe", 50, unscoped.SearchOptions{IncludeLockfiles: true})
		if err != nil {
			t.Fatalf("SearchUnordered(timeout) error = %v", err)
		}
		if unorderedPartial.Partial == nil || unorderedPartial.DocumentsNotSearched != -1 {
			t.Fatalf("SearchUnordered(timeout) = %+v, want Partial != nil and DocumentsNotSearched=-1", unorderedPartial)
		}
		assertFastPathSessionCleanLive(t, ctx, db, "after SearchUnordered 57014")

		longSearcher := &unscoped.Searcher{
			Store: postgres.NewSQLReadStore(db), Budget: 10 * time.Second, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		okPage, err := longSearcher.SearchGroupedWithOptions(ctx, "hexprobe", 50, 0, unscoped.SearchOptions{IncludeLockfiles: true})
		if err != nil || okPage.Partial != nil || len(okPage.Groups) != 2 {
			t.Fatalf("follow-up SearchGrouped = (%+v, %v), want 2 exact groups", okPage, err)
		}
	})
}
