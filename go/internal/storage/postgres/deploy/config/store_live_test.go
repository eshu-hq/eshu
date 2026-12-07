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
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openDeployConfigLiveDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run deploy config live Postgres proof")
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn == "1" {
		baseDSN, err := postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget deploy config proof DSN to postgres: %v", err)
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

func explainDeployJSON(t *testing.T, ctx context.Context, db *sql.DB, label, query string, args ...any) map[string]any {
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
	t.Logf("PG18 EXPLAIN [%s]: exec_ms=%.3f root_node=%v index=%v", label, execMs, plan["Node Type"], plan["Index Name"])
	return plan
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

func TestDeployConfigStoreLiveExplainIndexScan(t *testing.T) {
	ctx, db, prefix := openDeployConfigLiveDB(t)

	// Seed general Variable rows alongside selective deploy-config rows via set-based
	// generate_series so ANALYZE exercises content_entities_config_kind_partial_idx
	// for both global and single-repo LIMIT queries.
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
)
SELECT
    $1 || 'bg_' || g::text,
    $1 || 'repo_' || (g % 4)::text,
    'src/file_' || (g % 20)::text || '.java',
    'Variable',
    'var_' || g::text,
    g,
    g,
    'java',
    '',
    '{"type":"String"}'::jsonb,
    NOW()
FROM generate_series(1, 2000) AS g`,
		prefix,
	); err != nil {
		t.Fatalf("seed background Variable rows: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (
    entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, language, source_cache, metadata, indexed_at
)
SELECT
    $1 || 'cfg_' || lpad((g - 1)::text, 4, '0'),
    $1 || 'repo_' || ((g - 1) % 4)::text,
    'conf/file_' || lpad((g - 1)::text, 4, '0') || '.xml',
    'Variable',
    (ARRAY['datasource','jndi_resource','servlet_declaration','secret_reference'])[1 + ((g - 1) % 4)] || ':item_' || lpad((g - 1)::text, 4, '0'),
    g,
    g,
    'deploy_config',
    '',
    jsonb_build_object(
        'config_kind', (ARRAY['datasource','jndi_resource','servlet_declaration','secret_reference'])[1 + ((g - 1) % 4)],
        'provider', 'vault',
        'host', 'db-' || ((g - 1) % 3)::text || '.internal'
    ),
    NOW()
FROM generate_series(1, 1600) AS g`,
		prefix,
	); err != nil {
		t.Fatalf("seed deploy config rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE content_entities"); err != nil {
		t.Fatalf("ANALYZE content_entities: %v", err)
	}

	// Unfiltered AllRepos LIMIT 10 must walk content_entities_config_kind_partial_idx
	// directly in keyset order with zero Sort node.
	qAll, aAll := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		AllowAllRepos: true,
		Limit:         10,
	})
	planAll := explainDeployJSON(t, ctx, db, "unfiltered_all_repos", qAll, aAll...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "unfiltered_all_repos", planAll, true)

	// Single-repo unfiltered query also walks the leading (repo_id, relative_path, start_line, entity_id) order without Sort.
	qSingle, aSingle := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		RepoIDs: []string{prefix + "repo_0"},
		Limit:   10,
	})
	planSingle := explainDeployJSON(t, ctx, db, "single_repo_unfiltered", qSingle, aSingle...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "single_repo_unfiltered", planSingle, true)

	// Multi-repo + keyset cursor continuation + config_kind filter must use the partial index without Seq Scan.
	qMulti, aMulti := deployconfig.BuildListQueryForTest(deployconfig.Filter{
		RepoIDs:    []string{prefix + "repo_0", prefix + "repo_2"},
		ConfigKind: "datasource",
		Limit:      10,
		After: &deployconfig.Cursor{
			RepoID:       prefix + "repo_0",
			RelativePath: "conf/file_0000.xml",
			StartLine:    1,
			EntityID:     prefix + "cfg_0000",
		},
	})
	planMulti := explainDeployJSON(t, ctx, db, "multi_repo_cursor_config_kind", qMulti, aMulti...)
	assertExplainUsesPartialIndexWithoutSeqScan(t, "multi_repo_cursor_config_kind", planMulti, false)
}
