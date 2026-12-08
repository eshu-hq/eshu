// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	deployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openDeployConfigLiveDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if dsn == "" || optIn == "1" {
		baseDSN := dsn
		if baseDSN != "" {
			var err error
			baseDSN, err = postgresproof.WithDatabase(dsn, "postgres")
			if err != nil {
				t.Fatalf("retarget deploy config proof DSN to postgres: %v", err)
			}
		}
		template := postgresproof.OpenBootstrapTemplate(t, baseDSN, optIn, 5*time.Minute,
			postgresproof.FlavourPublicBootstrap,
			func(ctx context.Context, database *sql.DB) error {
				return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
			})
		ctx, db := postgresproof.OpenBootstrapTemplateClone(t, baseDSN, optIn, 5*time.Minute, template)
		return ctx, db, fmt.Sprintf("repository:deploycfg_live_%d_", time.Now().UnixNano())
	}

	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_TEST_DSN: %v", err)
	}
	if cfg.Database == "" || cfg.Database == "postgres" {
		t.Fatalf("ESHU_POSTGRES_TEST_DSN database %q requires ESHU_POSTGRES_DISPOSABLE=1", cfg.Database)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	prefix := fmt.Sprintf("repository:deploycfg_live_%d_", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM content_entities WHERE repo_id LIKE $1", prefix+"%")
	})
	return ctx, db, prefix
}

func seedDeployEntity(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	entityID, repoID, relPath, entityType, entityName string,
	startLine int,
	sourceCache string,
	metadataJSON string,
) {
	t.Helper()
	_, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
) VALUES ($1, $2, $3, $4, $5, $6, $6, 'deploy_config', $7, $8::jsonb, NOW())
ON CONFLICT (entity_id) DO UPDATE SET
    source_cache = EXCLUDED.source_cache,
    metadata = EXCLUDED.metadata`,
		entityID, repoID, relPath, entityType, entityName, startLine, sourceCache, metadataJSON,
	)
	if err != nil {
		t.Fatalf("seed content_entities %s: %v", entityID, err)
	}
}

func TestDeployConfigStoreLiveBootstrapPaginationSourceCacheAndFilters(t *testing.T) {
	ctx, db, prefix := openDeployConfigLiveDB(t)

	// Re-applying bootstrap must remain idempotent and keep the partial index valid.
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("re-apply bootstrap schema: %v", err)
	}
	var indisvalid, indisready bool
	var indexDef string
	err := db.QueryRowContext(ctx, `
SELECT i.indisvalid, i.indisready, pg_get_indexdef(i.indexrelid)
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public'
  AND c.relname = 'content_entities_config_kind_partial_idx'`,
	).Scan(&indisvalid, &indisready, &indexDef)
	if err != nil {
		t.Fatalf("lookup content_entities_config_kind_partial_idx: %v", err)
	}
	if !indisvalid || !indisready {
		t.Fatalf("partial index not valid/ready (valid=%v ready=%v): %s", indisvalid, indisready, indexDef)
	}
	if !strings.Contains(indexDef, "repo_id, relative_path, start_line, entity_id") {
		t.Fatalf("unexpected partial index column order: %s", indexDef)
	}

	repoA := prefix + "a"
	repoB := prefix + "b"
	repoC := prefix + "c"

	seedDeployEntity(t, ctx, db, prefix+"e1", repoA, "META-INF/context.xml", "Variable",
		"datasource:jdbc/Core", 4, "RAW_SOURCE_LEAK_MUST_NOT_RETURN",
		`{"config_kind":"datasource","jndi_name":"jdbc/Core","host":"pg.internal","password":"LEAK_META_PASSWORD","source_cache":"LEAK_META_BODY"}`)
	seedDeployEntity(t, ctx, db, prefix+"e2", repoA, "WEB-INF/web.xml", "Variable",
		"servlet_declaration:Orders", 10, "RAW_SOURCE_LEAK_2",
		`{"config_kind":"servlet_declaration","servlet_name":"Orders","token":"LEAK_TOKEN"}`)
	seedDeployEntity(t, ctx, db, prefix+"e3", repoA, "WEB-INF/web.xml", "Variable",
		"jndi_resource:mail/Session", 22, "RAW_SOURCE_LEAK_3",
		`{"config_kind":"jndi_resource","jndi_name":"mail/Session"}`)
	seedDeployEntity(t, ctx, db, prefix+"e4", repoB, "src/main/resources/application.properties", "Variable",
		"secret_reference:vault:db", 8, "RAW_SOURCE_LEAK_B",
		`{"config_kind":"secret_reference","provider":"vault","key_name":"db","ref_path":"secret/data/db"}`)
	seedDeployEntity(t, ctx, db, prefix+"e5", repoC, "conf/server.xml", "Variable",
		"secret_reference:ssm:api_key", 15, "RAW_SOURCE_LEAK_C",
		`{"config_kind":"secret_reference","provider":"ssm","key_name":"api_key","ref_path":"/prod/api_key"}`)

	// Non-deploy Variable and non-Variable rows in repoA must never appear.
	seedDeployEntity(t, ctx, db, prefix+"noise_var", repoA, "src/main/App.java", "Variable",
		"x", 1, "int x = 1;", `{"type":"int"}`)
	seedDeployEntity(t, ctx, db, prefix+"noise_fn", repoA, "src/main/App.java", "Function",
		"main", 2, "void main() {}", `{"config_kind":"datasource"}`)

	store := deployconfig.NewStore(postgres.NewSQLReadStore(db))

	emptyPage, err := store.List(ctx, deployconfig.Filter{AllowAllRepos: false, Limit: 10})
	if err != nil || len(emptyPage.Items) != 0 || emptyPage.Truncated {
		t.Fatalf("empty scope got page=%+v err=%v, want empty non-truncated", emptyPage, err)
	}

	// Multi-repo filter [repoA, repoC] excludes repoB, walks deterministic keyset pages of size 2.
	var collected []deployconfig.Item
	var cursor *deployconfig.Cursor
	for pageIdx := 0; pageIdx < 5; pageIdx++ {
		page, listErr := store.List(ctx, deployconfig.Filter{
			RepoIDs: []string{repoC, repoA},
			Limit:   2,
			After:   cursor,
		})
		if listErr != nil {
			t.Fatalf("List page %d: %v", pageIdx, listErr)
		}
		collected = append(collected, page.Items...)
		if !page.Truncated {
			if page.NextCursor != nil {
				t.Fatalf("final page unexpectedly had NextCursor %+v", page.NextCursor)
			}
			break
		}
		if page.NextCursor == nil {
			t.Fatalf("truncated page %d missing NextCursor", pageIdx)
		}
		cursor = page.NextCursor
	}

	wantIDs := []string{prefix + "e1", prefix + "e2", prefix + "e3", prefix + "e5"}
	if len(collected) != len(wantIDs) {
		t.Fatalf("paginated count = %d, want %d: %+v", len(collected), len(wantIDs), collected)
	}
	for i, item := range collected {
		if item.EntityID != wantIDs[i] {
			t.Errorf("item[%d].EntityID = %q, want %q", i, item.EntityID, wantIDs[i])
		}
		if item.SourceCache != "" {
			t.Fatalf("item[%d].SourceCache = %q, want empty", i, item.SourceCache)
		}
		if withheld, _ := item.Metadata["source_cache_withheld"].(bool); !withheld {
			t.Errorf("item[%d] missing source_cache_withheld=true: %+v", i, item.Metadata)
		}
		for _, badKey := range []string{"password", "token", "source_cache"} {
			if _, exists := item.Metadata[badKey]; exists {
				t.Fatalf("item[%d] retained forbidden metadata key %q", i, badKey)
			}
		}
	}

	// Targeted attribute filters.
	dsPage, err := store.List(ctx, deployconfig.Filter{
		RepoIDs:    []string{repoA, repoB, repoC},
		ConfigKind: "datasource",
		JNDIName:   "jdbc/Core",
		Host:       "pg.internal",
		Limit:      10,
	})
	if err != nil || len(dsPage.Items) != 1 || dsPage.Items[0].EntityID != prefix+"e1" {
		t.Fatalf("filtered datasource page = %+v err=%v", dsPage, err)
	}

	ssmPage, err := store.List(ctx, deployconfig.Filter{
		RepoIDs:  []string{repoA, repoB, repoC},
		Provider: "ssm",
		Limit:    10,
	})
	if err != nil || len(ssmPage.Items) != 1 || ssmPage.Items[0].EntityID != prefix+"e5" {
		t.Fatalf("filtered ssm page = %+v err=%v", ssmPage, err)
	}
}

type explainSummary struct {
	plan          map[string]any
	execMs        float64
	sharedBuffers int64
	rowsRemoved   int64
	actualRows    int64
	nodes         []string
}

func explainDeployJSON(t *testing.T, ctx context.Context, db *sql.DB, label, query string, args ...any) explainSummary {
	t.Helper()
	var raw json.RawMessage
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN failed: %v\nSQL: %s", label, err, query)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	if plan == nil {
		t.Fatalf("%s EXPLAIN JSON missing Plan", label)
	}
	execMs, _ := docs[0]["Execution Time"].(float64)
	hit, _ := plan["Shared Hit Blocks"].(float64)
	read, _ := plan["Shared Read Blocks"].(float64)
	actualRows, _ := plan["Actual Rows"].(float64)
	var rowsRemoved int64
	var nodes []string
	walkExplainNodes(plan, func(node map[string]any) {
		nt, _ := node["Node Type"].(string)
		idx, _ := node["Index Name"].(string)
		rel, _ := node["Relation Name"].(string)
		if idx != "" {
			nodes = append(nodes, fmt.Sprintf("%s(%s)", nt, idx))
		} else if rel != "" {
			nodes = append(nodes, fmt.Sprintf("%s(%s)", nt, rel))
		} else {
			nodes = append(nodes, nt)
		}
		if rem, ok := node["Rows Removed by Filter"].(float64); ok {
			rowsRemoved += int64(rem)
		}
	})
	summary := explainSummary{
		plan:          plan,
		execMs:        execMs,
		sharedBuffers: int64(hit) + int64(read),
		rowsRemoved:   rowsRemoved,
		actualRows:    int64(actualRows),
		nodes:         nodes,
	}
	t.Logf("PG18 EXPLAIN [%s]: exec_ms=%.3f rows=%d removed=%d buffers=%d plan=%s",
		label, summary.execMs, summary.actualRows, summary.rowsRemoved, summary.sharedBuffers, strings.Join(summary.nodes, " -> "))
	return summary
}

func walkExplainNodes(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkExplainNodes(m, visit)
		}
	}
}

func assertExplainUsesPartialIndexWithoutSeqScan(t *testing.T, label string, plan map[string]any, forbidSort bool) {
	t.Helper()
	var usedIndex bool
	var sawSeqScan, sawSort bool
	var seen []string
	walkExplainNodes(plan, func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		if nodeType == "Seq Scan" && node["Relation Name"] == "content_entities" {
			sawSeqScan = true
		}
		if nodeType == "Sort" {
			sawSort = true
		}
		if idx, _ := node["Index Name"].(string); idx != "" {
			seen = append(seen, idx)
			if idx == "content_entities_config_kind_partial_idx" {
				usedIndex = true
			}
		}
	})
	if sawSeqScan {
		raw, _ := json.Marshal(plan)
		t.Fatalf("%s unexpectedly Seq Scanned content_entities: %s", label, raw)
	}
	if !usedIndex {
		raw, _ := json.Marshal(plan)
		t.Fatalf("%s did not use content_entities_config_kind_partial_idx; seen=%v plan=%s", label, seen, raw)
	}
	if forbidSort && sawSort {
		raw, _ := json.Marshal(plan)
		t.Fatalf("%s unexpectedly executed a Sort node instead of index-ordered scan: %s", label, raw)
	}
}

func seedScaledDeployConfigCorpus(t *testing.T, ctx context.Context, db *sql.DB, prefix string, polyglotNoise, javaNoise, deployRows int) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
)
SELECT
    $1 || 'poly_' || lpad(g::text, 6, '0'),
    $1 || 'repo_' || lpad(((g - 1) % 16)::text, 2, '0'),
    'src/pkg_' || lpad((g % 20)::text, 2, '0') || '/mod_' || (g % 10)::text || '.code',
    CASE WHEN g % 20 < 7 THEN 'Function' WHEN g % 20 < 11 THEN 'Class' ELSE 'Variable' END,
    'sym_' || g::text, (g % 500) + 1, (g % 500) + 12,
    (ARRAY['ansible','dockerfile','go','java','python','typescript'])[1 + ((g - 1) % 6)],
    '', '{"type":"String"}'::jsonb, NOW()
FROM generate_series(1, $2) AS g`, prefix, polyglotNoise); err != nil {
		t.Fatalf("seed polyglot noise rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
)
SELECT
    $1 || 'java_' || lpad(g::text, 6, '0'),
    $1 || 'repo_' || lpad((16 + ((g - 1) % 4))::text, 2, '0'),
    'src/main/java/com/example/Service_' || (g % 25)::text || '.java',
    CASE WHEN g % 20 < 7 THEN 'Function' WHEN g % 20 < 11 THEN 'Class' ELSE 'Variable' END,
    'jvar_' || g::text, (g % 500) + 1, (g % 500) + 12,
    'java', '', '{"type":"String"}'::jsonb, NOW()
FROM generate_series(1, $2) AS g`, prefix, javaNoise); err != nil {
		t.Fatalf("seed java noise rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
)
SELECT
    $1 || 'cfg_' || lpad(g::text, 5, '0'),
    $1 || 'repo_' || lpad((16 + ((g - 1) % 4))::text, 2, '0'),
    'conf/file_' || lpad(((g - 1) / 4)::text, 4, '0') || '.xml',
    'Variable',
    (ARRAY['datasource','jndi_resource','servlet_declaration','secret_reference'])[1 + (((g - 1) / 4) % 4)] || ':item_' || lpad(g::text, 5, '0'),
    (g % 200) + 1, (g % 200) + 1, 'deploy_config', '',
    jsonb_build_object(
        'config_kind', (ARRAY['datasource','jndi_resource','servlet_declaration','secret_reference'])[1 + (((g - 1) / 4) % 4)],
        'provider', 'vault',
        'host', 'db-' || ((g - 1) % 3)::text || '.internal'
    ),
    NOW()
FROM generate_series(1, $2) AS g`, prefix, deployRows); err != nil {
		t.Fatalf("seed deploy config rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE content_entities"); err != nil {
		t.Fatalf("ANALYZE content_entities: %v", err)
	}
}

func TestDeployConfigStoreLiveExplainIndexScan(t *testing.T) {
	ctx, db, prefix := openDeployConfigLiveDB(t)
	seedScaledDeployConfigCorpus(t, ctx, db, prefix, 16000, 4000, 2000)

	qAll, aAll := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		AllowAllRepos: true,
		Limit:         50,
	})
	sumAll := explainDeployJSON(t, ctx, db, "unfiltered_all_repos", qAll, aAll...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "unfiltered_all_repos", sumAll.plan, true)
	if sumAll.actualRows != 51 {
		t.Fatalf("unfiltered_all_repos actualRows = %d, want 51 (LIMIT 50 + 1)", sumAll.actualRows)
	}

	qSingle, aSingle := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		RepoIDs: []string{prefix + "repo_17"},
		Limit:   50,
	})
	sumSingle := explainDeployJSON(t, ctx, db, "single_repo_unfiltered", qSingle, aSingle...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "single_repo_unfiltered", sumSingle.plan, true)
	if sumSingle.actualRows != 51 {
		t.Fatalf("single_repo_unfiltered actualRows = %d, want 51 (LIMIT 50 + 1)", sumSingle.actualRows)
	}

	qMulti, aMulti := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		RepoIDs:    []string{prefix + "repo_16", prefix + "repo_18"},
		ConfigKind: "datasource",
		Limit:      50,
		After: &deployconfig.Cursor{
			RepoID:       prefix + "repo_16",
			RelativePath: "conf/file_0000.xml",
			StartLine:    1,
			EntityID:     prefix + "cfg_00001",
		},
	})
	sumMulti := explainDeployJSON(t, ctx, db, "multi_repo_cursor_config_kind", qMulti, aMulti...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "multi_repo_cursor_config_kind", sumMulti.plan, false)
	if sumMulti.actualRows != 51 {
		t.Fatalf("multi_repo_cursor_config_kind actualRows = %d, want 51 (LIMIT 50 + 1)", sumMulti.actualRows)
	}

	t.Run("BeforeAfterIndexBenefit", runBeforeAfterIndexBenefit)
}

func runBeforeAfterIndexBenefit(t *testing.T) {
	ctx, db, prefix := openDeployConfigLiveDB(t)
	seedScaledDeployConfigCorpus(t, ctx, db, prefix, 16000, 4000, 1200)

	qAll, aAll := deployconfig.BuildListQueryForTest(deployconfig.Filter{AllowAllRepos: true, Limit: 50})
	qSingle, aSingle := deployconfig.BuildListQueryForTest(deployconfig.Filter{RepoIDs: []string{prefix + "repo_17"}, Limit: 50})

	if _, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS content_entities_config_kind_partial_idx"); err != nil {
		t.Fatalf("drop partial index for BEFORE proof: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE content_entities"); err != nil {
		t.Fatalf("ANALYZE BEFORE: %v", err)
	}

	// Warmup + measure BEFORE (index absent).
	_ = explainDeployJSON(t, ctx, db, "before_warmup_all", qAll, aAll...)
	beforeAll := explainDeployJSON(t, ctx, db, "before_unfiltered_all_repos", qAll, aAll...)
	beforeSingle := explainDeployJSON(t, ctx, db, "before_single_repo_unfiltered", qSingle, aSingle...)
	if beforeAll.actualRows != 51 || beforeSingle.actualRows != 51 {
		t.Fatalf("BEFORE row counts = (%d, %d), want (51, 51)", beforeAll.actualRows, beforeSingle.actualRows)
	}
	if beforeAll.rowsRemoved == 0 {
		t.Fatalf("BEFORE unfiltered_all_repos filtered 0 rows; corpus failed to exercise pre-index scan cost")
	}

	// Recreate via embedded migration 453 SQL and verify AFTER plan, buffer drop, and latency drop.
	var migSQL string
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Name == "content_entities_config_kind_partial_idx" {
			migSQL = def.SQL
			break
		}
	}
	if migSQL == "" {
		t.Fatal("missing embedded migration content_entities_config_kind_partial_idx")
	}
	if _, err := db.ExecContext(ctx, migSQL); err != nil {
		t.Fatalf("recreate partial index via migration 453: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE content_entities"); err != nil {
		t.Fatalf("ANALYZE AFTER: %v", err)
	}

	_ = explainDeployJSON(t, ctx, db, "after_warmup_all", qAll, aAll...)
	afterAll := explainDeployJSON(t, ctx, db, "after_unfiltered_all_repos", qAll, aAll...)
	afterSingle := explainDeployJSON(t, ctx, db, "after_single_repo_unfiltered", qSingle, aSingle...)

	assertExplainUsesPartialIndexWithoutSeqScan(t, "after_unfiltered_all_repos", afterAll.plan, true)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "after_single_repo_unfiltered", afterSingle.plan, true)
	if afterAll.actualRows != 51 || afterSingle.actualRows != 51 {
		t.Fatalf("AFTER row counts = (%d, %d), want (51, 51)", afterAll.actualRows, afterSingle.actualRows)
	}
	if afterAll.sharedBuffers >= beforeAll.sharedBuffers || afterSingle.sharedBuffers >= beforeSingle.sharedBuffers {
		t.Fatalf("expected buffer reduction with partial index: all=%d->%d single=%d->%d",
			beforeAll.sharedBuffers, afterAll.sharedBuffers, beforeSingle.sharedBuffers, afterSingle.sharedBuffers)
	}
	if afterAll.execMs >= beforeAll.execMs {
		t.Fatalf("expected latency reduction on unfiltered_all_repos: before=%.3fms after=%.3fms",
			beforeAll.execMs, afterAll.execMs)
	}
	if afterAll.execMs >= 5.0 || afterSingle.execMs >= 5.0 {
		t.Fatalf("AFTER indexed latency exceeded 5.0ms budget: all=%.3fms single=%.3fms",
			afterAll.execMs, afterSingle.execMs)
	}
}
