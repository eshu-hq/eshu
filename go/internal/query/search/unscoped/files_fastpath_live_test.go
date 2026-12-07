// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12314 disposable PostgreSQL 18 proof of SearchGrouped and SearchUnordered fast paths: EXPLAIN (FORMAT JSON) uses content_files_content_lower_trgm_idx with no Sort for SearchUnordered, exact match_count DESC/repo_id ASC ordering, literal wildcard escaping, limit+1 early stop, and 57014 savepoint rollback leaving enable_indexscan=on and statement_timeout=0
//eshu:readiness:env ESHU_CONTENT_SEARCH_PROOF_DISPOSABLE ESHU_CONTENT_SEARCH_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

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

func openFastPathLiveFixture(t *testing.T, withHeavyDoc bool) (context.Context, *sql.DB) {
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
		`CREATE FUNCTION eshu_require_content_substring_indexes_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
		`CREATE FUNCTION eshu_require_content_lower_trgm_index_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
	}
	if withHeavyDoc {
		// Repeat all trigrams of "hexprobe" across ~16 MB without matching the
		// contiguous substring until the end so the GIN bitmap forces TOAST
		// decompression and full recheck, guaranteeing 57014 under a 1 ms budget.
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
		`VACUUM ANALYZE content_files`,
	)
	for _, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed fast-path live fixture: %v\n%s", err, stmt)
		}
	}
	return ctx, db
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

func TestFastPathPlansOrderingAndLiteralEscapeLive(t *testing.T) {
	ctx, db := openFastPathLiveFixture(t, false)
	stmts := unscoped.FastPathStatements()

	groupedPlan, groupedRaw := explainFastPathPlan(t, ctx, db, stmts.GroupedFirst, querycontract.EscapeLikeLiteral("terraform"), int64(51), int64(0))
	groupedNodes := strings.Join(collectFastPathNodes(groupedPlan), " ")
	t.Logf("GroupedFirst EXPLAIN nodes: %s", groupedNodes)
	if !strings.Contains(groupedNodes, "Bitmap Index Scan/content_files_content_lower_trgm_idx") {
		t.Fatalf("GroupedFirst plan missing content_files_content_lower_trgm_idx: %s\n%s", groupedNodes, groupedRaw)
	}
	if strings.Contains(groupedNodes, "Seq Scan") {
		t.Fatalf("GroupedFirst plan fell back to Seq Scan: %s", groupedNodes)
	}

	unorderedPlan, unorderedRaw := explainFastPathPlan(t, ctx, db, stmts.UnorderedFirst, querycontract.EscapeLikeLiteral("terraform"), int64(51))
	unorderedNodes := strings.Join(collectFastPathNodes(unorderedPlan), " ")
	t.Logf("UnorderedFirst EXPLAIN nodes: %s", unorderedNodes)
	if !strings.Contains(unorderedNodes, "Bitmap Index Scan/content_files_content_lower_trgm_idx") {
		t.Fatalf("UnorderedFirst plan missing content_files_content_lower_trgm_idx: %s\n%s", unorderedNodes, unorderedRaw)
	}
	for _, banned := range []string{"Seq Scan", "Sort/"} {
		if strings.Contains(unorderedNodes, banned) {
			t.Fatalf("UnorderedFirst plan contains forbidden %q: %s\n%s", banned, unorderedNodes, unorderedRaw)
		}
	}

	searcher := &unscoped.Searcher{
		Store:  postgres.NewSQLReadStore(db),
		Budget: 5 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	// Oracle verification for exact match_count DESC, repo_id ASC ordering and pagination.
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
	if err != nil {
		t.Fatalf("SearchGrouped(page1) error = %v", err)
	}
	if !page1.More || page1.Partial != nil || page1.DocumentsNotSearched != 0 {
		t.Fatalf("page1 = %+v, want More=true Partial=nil DocumentsNotSearched=0", page1)
	}
	if fmt.Sprint(page1.Groups) != fmt.Sprint(wantGroups[:3]) {
		t.Fatalf("page1 groups = %+v, want %+v", page1.Groups, wantGroups[:3])
	}

	page2, err := searcher.SearchGrouped(ctx, "terraform", 3, 3)
	if err != nil {
		t.Fatalf("SearchGrouped(page2) error = %v", err)
	}
	if len(page2.Groups) != 3 || fmt.Sprint(page2.Groups) != fmt.Sprint(wantGroups[3:6]) {
		t.Fatalf("page2 groups = %+v, want %+v", page2.Groups, wantGroups[3:6])
	}

	// Literal %, _, \ escaping must exclude LIKE wildcard decoys.
	pctPage, err := searcher.SearchGrouped(ctx, "duckdb_100%", 50, 0)
	if err != nil {
		t.Fatalf("SearchGrouped(duckdb_100%%) error = %v", err)
	}
	var pctTotal int64
	for _, g := range pctPage.Groups {
		pctTotal += g.MatchCount
	}
	if pctTotal != 2 {
		t.Fatalf("literal %%/_ match total = %d, want 2 (decoy duckdbX100Y must not match); groups=%+v", pctTotal, pctPage.Groups)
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
		t.Fatalf("literal backslash match total = %d, want 1 (decoy duckdbZpath must not match); groups=%+v", bsTotal, bsPage.Groups)
	}

	// SearchUnordered exhausted vs limit+1 early stop.
	exhausted, err := searcher.SearchUnordered(ctx, "terraform", 500)
	if err != nil {
		t.Fatalf("SearchUnordered(exhausted) error = %v", err)
	}
	if exhausted.More || exhausted.Partial != nil || exhausted.DocumentsNotSearched != 0 {
		t.Fatalf("exhausted = %+v, want More=false Partial=nil DocumentsNotSearched=0", exhausted)
	}
	earlyStop, err := searcher.SearchUnordered(ctx, "terraform", 5)
	if err != nil {
		t.Fatalf("SearchUnordered(earlyStop) error = %v", err)
	}
	if !earlyStop.More || len(earlyStop.Files) != 5 || earlyStop.Partial != nil || earlyStop.DocumentsNotSearched != -1 {
		t.Fatalf("earlyStop = %+v, want More=true 5 files Partial=nil DocumentsNotSearched=-1", earlyStop)
	}

	// Non-trigram SearchUnordered falls back safely to ordered walk.
	noTrigram, err := searcher.SearchUnordered(ctx, "zz", 50)
	if err != nil {
		t.Fatalf("SearchUnordered(zz) error = %v", err)
	}
	if len(noTrigram.Files) != 3 || noTrigram.More || noTrigram.DocumentsNotSearched != 0 {
		t.Fatalf("noTrigram = %+v, want 3 exact rows", noTrigram)
	}
}

func TestFastPathSavepointTimeoutRecoveryLive(t *testing.T) {
	ctx, db := openFastPathLiveFixture(t, true)
	db.SetMaxOpenConns(1)

	shortSearcher := &unscoped.Searcher{
		Store:  postgres.NewSQLReadStore(db),
		Budget: 1 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	groupedPartial, err := shortSearcher.SearchGrouped(ctx, "hexprobe", 50, 0)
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
	assertSessionCleanLive(t, ctx, db, "after SearchGrouped 57014")

	unorderedPartial, err := shortSearcher.SearchUnordered(ctx, "hexprobe", 50)
	if err != nil {
		t.Fatalf("SearchUnordered(timeout) error = %v", err)
	}
	if unorderedPartial.Partial == nil || unorderedPartial.DocumentsNotSearched != -1 {
		t.Fatalf("SearchUnordered(timeout) = %+v, want Partial != nil and DocumentsNotSearched=-1", unorderedPartial)
	}
	assertSessionCleanLive(t, ctx, db, "after SearchUnordered 57014")

	// Confirm the same single-connection pool completes a subsequent generous search cleanly.
	longSearcher := &unscoped.Searcher{
		Store:  postgres.NewSQLReadStore(db),
		Budget: 10 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	okPage, err := longSearcher.SearchGrouped(ctx, "hexprobe", 50, 0)
	if err != nil || okPage.Partial != nil || len(okPage.Groups) != 2 {
		t.Fatalf("follow-up SearchGrouped = (%+v, %v), want 2 exact groups", okPage, err)
	}
}

func assertSessionCleanLive(t *testing.T, ctx context.Context, db *sql.DB, stage string) {
	t.Helper()
	var indexScan, timeout string
	if err := db.QueryRowContext(ctx, `SELECT current_setting('enable_indexscan'), current_setting('statement_timeout')`).Scan(&indexScan, &timeout); err != nil {
		t.Fatalf("%s: inspect session settings: %v", stage, err)
	}
	if indexScan != "on" || timeout != "0" {
		t.Fatalf("%s: session leaked settings enable_indexscan=%q statement_timeout=%q, want on / 0", stage, indexScan, timeout)
	}
}
