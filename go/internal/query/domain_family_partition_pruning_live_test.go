// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11944 disposable PostgreSQL 18 proof that advisory catalog, security-alert aggregate, and cloud inventory hot readers prune the LIST-partitioned fact_records to one leaf via domain_family under custom and generic plans with exact BEFORE/AFTER row parity
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var pruningDomainFamilyPredicateRE = regexp.MustCompile(`\s+AND (?:fact|pkg|own_cve|fact_records)\.domain_family = '[a-z_]+'`)

type pruningExplainSummary struct {
	Leaves        []string
	RootSharedHit int64
	PlanningMS    float64
	ExecutionMS   float64
}

type pruningCase struct {
	name         string
	query        string
	args         []any
	prepareTypes string
	executeArgs  string
	wantLeaf     string
}

func stripDomainFamilyPruning(query string) string {
	return pruningDomainFamilyPredicateRE.ReplaceAllString(query, "")
}

func setupPruningPartitionedSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (generation_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL,
			source_system TEXT NOT NULL DEFAULT 'test', source_confidence TEXT NOT NULL DEFAULT 'high',
			schema_version TEXT NOT NULL DEFAULT '1.0.0',
			observed_at TIMESTAMPTZ NOT NULL DEFAULT now(), ingested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
	}
	for _, family := range []string{"code", "documentation", "cloud_infra", "identity_secrets", "kubernetes_runtime", "supply_chain", "operations", "reducer_derived"} {
		ddl = append(ddl, fmt.Sprintf(`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply pruning proof DDL: %w", err)
		}
	}
	return nil
}

func seedPruningCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO ingestion_scopes VALUES ('scope:1', 'gen:1')`,
		`INSERT INTO scope_generations VALUES ('gen:1', 'scope:1', 'active'), ('gen:old', 'scope:1', 'superseded')`,
	}
	type row struct {
		id, gen, kind, family, payload string
		tomb                           bool
	}
	rows := []row{
		{"f-cve", "gen:1", "vulnerability.cve", "supply_chain", `{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","severity_label":"HIGH","cvss_score":"7.5","published_at":"2026-01-01T00:00:00Z","modified_at":"2026-01-02T00:00:00Z"}`, false},
		{"f-pkg", "gen:1", "vulnerability.affected_package", "supply_chain", `{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","ecosystem":"go","package_id":"pkg:golang/example.com/mod","purl":"pkg:golang/example.com/mod"}`, false},
		{"f-kev", "gen:1", "vulnerability.known_exploited", "supply_chain", `{"cve_id":"CVE-2026-0001","source":"cisa_kev"}`, false},
		{"f-cve-tomb", "gen:1", "vulnerability.cve", "supply_chain", `{"cve_id":"CVE-2026-9999","advisory_id":"GHSA-zzzz","source":"ghsa","severity_label":"LOW","cvss_score":"1.0"}`, true},
		{"f-cve-old", "gen:old", "vulnerability.cve", "supply_chain", `{"cve_id":"CVE-2026-8888","advisory_id":"GHSA-yyyy","source":"ghsa","severity_label":"LOW","cvss_score":"2.0"}`, false},
		{"f-alert", "gen:1", "reducer_security_alert_reconciliation", "reducer_derived", `{"provider":"github","provider_alert_id":"1","repository_id":"repo-1","package_id":"pkg:golang/example.com/mod","cve_ids":["CVE-2026-0001"],"ghsa_ids":["GHSA-aaaa-bbbb-cccc"],"provider_state":"open","reconciliation_status":"matched","source_freshness":"active"}`, false},
		{"f-cloud", "gen:1", "reducer_cloud_resource_identity", "reducer_derived", `{"cloud_resource_uid":"uid-1","provider":"aws","resource_type":"aws_s3_bucket","management_origin":"observed","account_id":"123456789012"}`, false},
		{"f-file", "gen:1", "file", "code", `{"relative_path":"main.go"}`, false},
		{"f-doc", "gen:1", "documentation_document", "documentation", `{"title":"readme"}`, false},
		{"f-aws", "gen:1", "aws_resource", "cloud_infra", `{"resource_type":"aws_s3_bucket"}`, false},
		{"f-iam", "gen:1", "aws_iam_principal", "identity_secrets", `{"principal":"alice"}`, false},
		{"f-k8s", "gen:1", "kubernetes_live.namespace", "kubernetes_runtime", `{"name":"prod"}`, false},
		{"f-inc", "gen:1", "incident.record", "operations", `{"title":"outage"}`, false},
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed scope/generation: %v", err)
		}
	}
	for _, r := range rows {
		if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, is_tombstone, payload) VALUES ($1, 'scope:1', $2, $3, $4, $5, $6::jsonb)`, r.id, r.gen, r.kind, r.family, r.tomb, r.payload); err != nil {
			t.Fatalf("seed fact %s: %v", r.id, err)
		}
	}
	// Seed 1,000 non-matching background rows per leaf (8,000 rows across all
	// eight domain families) so BEFORE vs AFTER plans reflect multi-page leaf
	// scan elimination rather than single-page micro fixtures, while keeping
	// the returned positive row sets unchanged.
	bulkLeaves := []struct {
		family string
		kind   string
	}{
		{"code", "file"},
		{"documentation", "documentation_document"},
		{"cloud_infra", "aws_resource"},
		{"identity_secrets", "aws_iam_principal"},
		{"kubernetes_runtime", "kubernetes_live.namespace"},
		{"supply_chain", "sbom.component"},
		{"operations", "incident.record"},
		{"reducer_derived", "reducer_workload_identity"},
	}
	for _, leaf := range bulkLeaves {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, is_tombstone, payload)
SELECT $1 || '-bg-' || g, 'scope:1', 'gen:1', $2, $1, FALSE,
       jsonb_build_object('seq', g, 'pad', repeat('x', 256))
FROM generate_series(1, 1000) AS g`, leaf.family, leaf.kind); err != nil {
			t.Fatalf("seed bulk leaf %s: %v", leaf.family, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}
}

func explainJSONPlan(t *testing.T, ctx context.Context, db *sql.DB, prepareTypes, executeArgs, query string, args []any, generic bool) pruningExplainSummary {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	var explainSQL string
	var explainArgs []any
	stmtName := fmt.Sprintf("prune_%d", time.Now().UnixNano())
	if generic {
		if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
			t.Fatalf("set generic plan mode: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
		defer func() { _, _ = conn.ExecContext(ctx, `RESET plan_cache_mode`) }()
		trimmed := strings.TrimSuffix(strings.TrimSpace(query), ";")
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s(%s) AS %s", stmtName, prepareTypes, trimmed)); err != nil {
			t.Fatalf("prepare generic: %v", err)
		}
		explainSQL = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s)", stmtName, executeArgs)
	} else {
		explainSQL = "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + strings.TrimSuffix(strings.TrimSpace(query), ";")
		explainArgs = args
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, explainSQL, explainArgs...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	var docs []struct {
		Plan          map[string]any `json:"Plan"`
		PlanningTime  float64        `json:"Planning Time"`
		ExecutionTime float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain json: err=%v docs=%d", err, len(docs))
	}
	leafSet := map[string]bool{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if rel, ok := node["Relation Name"].(string); ok && strings.HasPrefix(rel, "fact_records_") {
			if loops, ok := node["Actual Loops"].(float64); ok && loops > 0 {
				leafSet[rel] = true
			}
		}
		if plans, ok := node["Plans"].([]any); ok {
			for _, child := range plans {
				if childMap, ok := child.(map[string]any); ok {
					walk(childMap)
				}
			}
		}
	}
	walk(docs[0].Plan)
	leaves := make([]string, 0, len(leafSet))
	for leaf := range leafSet {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	summary := pruningExplainSummary{Leaves: leaves, PlanningMS: docs[0].PlanningTime, ExecutionMS: docs[0].ExecutionTime}
	if hit, ok := docs[0].Plan["Shared Hit Blocks"].(float64); ok {
		summary.RootSharedHit = int64(hit)
	}
	return summary
}

func queryRowJSONTexts(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) []string {
	t.Helper()
	wrapped := "SELECT row_to_json(t)::text FROM (" + strings.TrimSuffix(strings.TrimSpace(query), ";") + ") AS t"
	rows, err := db.QueryContext(ctx, wrapped, args...)
	if err != nil {
		t.Fatalf("parity query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("scan parity row: %v", err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("parity rows: %v", err)
	}
	slices.Sort(out)
	return out
}

// TestPartitionPruningAdvisoryAlertsCloudLive proves #11944 hot-reader
// domain_family partition pruning on live PostgreSQL 18 for one shipped
// query per reader family: advisory catalog (supply_chain), security-alert
// aggregate rollup (reducer_derived), and cloud inventory identities
// (reducer_derived). The post-524 LIST-partitioned fact_records is seeded
// across all eight leaves; the AFTER plans must execute exactly the one
// matching leaf under both force_custom_plan and force_generic_plan, and
// BEFORE (predicates stripped) vs AFTER must return identical rows.
func TestPartitionPruningAdvisoryAlertsCloudLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 partition pruning live proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "pruning_proof", setupPruningPartitionedSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	seedPruningCorpus(t, ctx, db)

	cloudSQL, cloudArgs := buildCloudInventoryIdentitiesSQL(cloudInventoryFilter{AllScopes: true, Limit: 10})
	cases := []pruningCase{
		{
			name:         "advisory_catalog",
			query:        advisory.ListCatalogQuery,
			args:         []any{"", "", "", false, 0.0, "", 10},
			prepareTypes: "text, text, text, boolean, numeric, text, integer",
			executeArgs:  "'', '', '', false, 0, '', 10",
			wantLeaf:     "fact_records_supply_chain",
		},
		{
			name:         "alerts_aggregate_rollup",
			query:        alerts.AggregateRollupSQL,
			args:         []any{[]string{}, "", "", "", "", "", "", []string{}},
			prepareTypes: "text[], text, text, text, text, text, text, text[]",
			executeArgs:  "ARRAY[]::text[], '', '', '', '', '', '', ARRAY[]::text[]",
			wantLeaf:     "fact_records_reducer_derived",
		},
		{
			name:         "cloud_inventory_identities",
			query:        cloudSQL,
			args:         cloudArgs,
			prepareTypes: "integer, integer",
			executeArgs:  "11, 0",
			wantLeaf:     "fact_records_reducer_derived",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeQuery := stripDomainFamilyPruning(tc.query)
			if beforeQuery == tc.query {
				t.Fatalf("%s: shipped query carries no strippable domain_family predicate", tc.name)
			}
			beforeRows := queryRowJSONTexts(t, ctx, db, beforeQuery, tc.args)
			afterRows := queryRowJSONTexts(t, ctx, db, tc.query, tc.args)
			if len(afterRows) == 0 {
				t.Fatalf("%s: AFTER returned no rows; positive parity case is vacuous", tc.name)
			}
			if !slices.Equal(beforeRows, afterRows) {
				t.Fatalf("%s: EXCEPT parity failed\nbefore=%v\nafter=%v", tc.name, beforeRows, afterRows)
			}
			for _, generic := range []bool{false, true} {
				mode := "force_custom_plan"
				if generic {
					mode = "force_generic_plan"
				}
				before := explainJSONPlan(t, ctx, db, tc.prepareTypes, tc.executeArgs, beforeQuery, tc.args, generic)
				after := explainJSONPlan(t, ctx, db, tc.prepareTypes, tc.executeArgs, tc.query, tc.args, generic)
				t.Logf("%s %s BEFORE leaves=%d %v root_shared_hit=%d planning_ms=%.3f execution_ms=%.3f AFTER leaves=%d %v root_shared_hit=%d planning_ms=%.3f execution_ms=%.3f rows=%d",
					tc.name, mode, len(before.Leaves), before.Leaves, before.RootSharedHit, before.PlanningMS, before.ExecutionMS,
					len(after.Leaves), after.Leaves, after.RootSharedHit, after.PlanningMS, after.ExecutionMS, len(afterRows))
				if !slices.Equal(after.Leaves, []string{tc.wantLeaf}) {
					t.Errorf("%s %s AFTER executed leaves = %v, want [%s]", tc.name, mode, after.Leaves, tc.wantLeaf)
				}
				if len(before.Leaves) <= len(after.Leaves) {
					t.Errorf("%s %s BEFORE executed leaves = %v, want strictly more than AFTER %v", tc.name, mode, before.Leaves, after.Leaves)
				}
				if after.RootSharedHit >= before.RootSharedHit {
					t.Errorf("%s %s AFTER root_shared_hit = %d, want strictly less than BEFORE %d", tc.name, mode, after.RootSharedHit, before.RootSharedHit)
				}
			}
		})
	}
}
