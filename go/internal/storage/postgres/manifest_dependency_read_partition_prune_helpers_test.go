// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// manifestPartitionPruneSeed seeds an 8-leaf partitioned corpus on the real
// post-524 migrated schema: 400 active git scopes (plus superseded prior full
// generations) with 60,000 code-partition manifest rows across npm, gradle,
// maven, and sbt (exact entity_name + sbt_binary_artifact, runtime + dev, and
// tombstones), plus 10,000 rows in each of the 7 non-code partitions (70,000
// non-code rows total).
const manifestPartitionPruneSeed = `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind,
     partition_key, observed_at, ingested_at, status, payload, active_generation_id)
SELECT 'pr-' || lpad(n::text, 3, '0'), 'repository', 'git', 'pr-' || n, 'git', 'pr-' || n,
       now(), now(), 'active', '{}'::jsonb, 'pr-' || lpad(n::text, 3, '0') || '-full'
FROM generate_series(1, 400) AS n;

INSERT INTO scope_generations
    (scope_id, generation_id, trigger_kind, is_delta, source_commit_sha,
     observed_at, ingested_at, status, activated_at)
SELECT 'pr-' || lpad(n::text, 3, '0'), 'pr-' || lpad(n::text, 3, '0') || g.suffix,
       'sync', false, 'sha' || g.suffix, now() - g.age, now() - g.age, g.status, now() - g.age
FROM generate_series(1, 400) AS n,
     (VALUES ('-old', 'superseded', interval '2 day'), ('-full', 'active', interval '1 day')) AS g(suffix, status, age);

INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'pr-' || lpad(n::text, 3, '0') || g.suffix || '-c-' || lpad(i::text, 3, '0'),
       'pr-' || lpad(n::text, 3, '0'), 'pr-' || lpad(n::text, 3, '0') || g.suffix,
       'content_entity', fact_domain_family('content_entity'),
       'pr:code:' || n || ':' || i, 'git', 'pr:code:' || n || ':' || i,
       timestamptz '2026-06-01 00:00:00+00' + ((n * 150 + i) || ' milliseconds')::interval,
       now(), (i % 29 = 0),
       jsonb_build_object(
           'repo_id', 'pr-' || lpad(n::text, 3, '0'),
           'relative_path', CASE WHEN i % 5 = 0 THEN 'dev/package.json' ELSE 'package.json' END,
           'entity_type', 'Variable', 'entity_name', d.name,
           'entity_metadata', jsonb_strip_nulls(jsonb_build_object(
               'config_kind', 'dependency', 'package_manager', d.manager,
               'sbt_binary_artifact', d.artifact,
               'development_dependency', CASE WHEN i % 5 = 0 THEN true ELSE NULL END,
               'version', '1.0.' || i)))
FROM generate_series(1, 400) AS n
CROSS JOIN (VALUES ('-old', 30), ('-full', 120)) AS g(suffix, lim)
CROSS JOIN LATERAL generate_series(0, g.lim - 1) AS i
CROSS JOIN LATERAL (
    SELECT CASE WHEN i % 60 = 0 THEN 'gradle' WHEN i % 60 = 1 THEN 'maven'
                WHEN i % 60 IN (2, 3) THEN 'sbt' ELSE 'npm' END AS manager,
           CASE WHEN i % 60 = 0 THEN 'org.example:gradle-lib-' || ((n + i) % 40)
                WHEN i % 60 = 1 THEN 'Org.Example:Maven-Lib-' || ((n + i) % 40)
                WHEN i % 60 = 2 THEN 'com.example:sbt-exact-' || ((n + i) % 30)
                WHEN i % 60 = 3 THEN 'com.example:sbt-cross-' || ((n + i) % 30)
                ELSE 'pkg-' || ((n * 31 + i * 17) % 1500) END AS name,
           CASE WHEN i % 60 = 3 THEN 'com.example:sbt-cross-' || ((n + i) % 30) || '_2.13' END AS artifact
) AS d;

INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'pr-nc-' || fam.idx || '-' || lpad(i::text, 5, '0'),
       'pr-' || lpad(((i % 400) + 1)::text, 3, '0'),
       'pr-' || lpad(((i % 400) + 1)::text, 3, '0') || '-full',
       fam.kind, fact_domain_family(fam.kind),
       'pr:nc:' || fam.idx || ':' || i, 'git', 'pr:nc:' || fam.idx || ':' || i,
       timestamptz '2026-06-02 00:00:00+00' + (i || ' milliseconds')::interval,
       now(), FALSE, jsonb_build_object('marker', fam.kind, 'seq', i)
FROM (VALUES
    (1, 'documentation_document'), (2, 'aws_resource'), (3, 'aws_iam_principal'),
    (4, 'kubernetes_live.service'), (5, 'vulnerability.cve'),
    (6, 'incident.record'), (7, 'reducer_cloud_resource_identity')
) AS fam(idx, kind)
CROSS JOIN generate_series(1, 10000) AS i;
`

type manifestPartitionPlanMetrics struct {
	execMS            float64
	sharedBuffers     int64
	actualRows        int64
	factRelations     []string
	nonCodeRelations  []string
	seqScanRelations  []string
	foldedProbeScans  int
	sbtBranchIdxScans int
	repoIndexScans    int
	totalFactLoops    int64
	hasGenericParam   bool
	codeScans         []string
	rawJSON           string
}

type manifestPartitionExplainNode struct {
	NodeType        string                         `json:"Node Type"`
	Relation        string                         `json:"Relation Name"`
	IndexName       string                         `json:"Index Name"`
	IndexCond       string                         `json:"Index Cond"`
	Filter          string                         `json:"Filter"`
	HashCond        string                         `json:"Hash Cond"`
	JoinFilter      string                         `json:"Join Filter"`
	ActualRows      float64                        `json:"Actual Rows"`
	ActualLoops     float64                        `json:"Actual Loops"`
	SharedHitBlocks float64                        `json:"Shared Hit Blocks"`
	SharedReadBlock float64                        `json:"Shared Read Blocks"`
	Plans           []manifestPartitionExplainNode `json:"Plans"`
}

func manifestPartitionPruneNames() []string {
	names := make([]string, 0, 108)
	for i := range 60 {
		names = append(names, fmt.Sprintf("pkg-%d", i))
	}
	for i := range 15 {
		names = append(names, fmt.Sprintf("org.example:gradle-lib-%d", i))
	}
	for i := range 10 {
		names = append(names, fmt.Sprintf("org.example:maven-lib-%d", i))
	}
	for i := range 8 {
		names = append(names, fmt.Sprintf("com.example:sbt-exact-%d", i))
	}
	for i := range 10 {
		names = append(names, fmt.Sprintf("com.example:sbt-cross-%d_2.13", i))
	}
	for i := range 5 {
		names = append(names, fmt.Sprintf("absent-pkg-%d", i))
	}
	return names
}

func stripDomainFamilyCodePredicate(query string) (string, bool) {
	var out strings.Builder
	removed := 0
	for _, line := range strings.SplitAfter(query, "\n") {
		if strings.TrimSpace(line) == "AND fact.domain_family = 'code'" {
			removed++
			continue
		}
		out.WriteString(line)
	}
	return out.String(), removed > 0
}

func assertMigratedEightLeafPartitionedSchema(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var relkind string
	if err := db.QueryRowContext(ctx,
		`SELECT relkind::text FROM pg_class WHERE oid = to_regclass('fact_records')`,
	).Scan(&relkind); err != nil {
		t.Fatalf("check fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (real post-524 partitioned schema)", relkind)
	}
	rows, err := db.QueryContext(ctx, `
SELECT c.relname FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = to_regclass('fact_records')
ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("list fact_records partitions: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan partition name: %v", err)
		}
		got = append(got, name)
	}
	want := []string{
		"fact_records_cloud_infra", "fact_records_code", "fact_records_documentation",
		"fact_records_identity_secrets", "fact_records_kubernetes_runtime",
		"fact_records_operations", "fact_records_reducer_derived", "fact_records_supply_chain",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("fact_records partitions = %v, want %v", got, want)
	}
	for _, idxName := range []string{
		"fact_records_active_package_dependency_folded_entity_idx",
		"fact_records_content_entity_dependency_variable_repo_idx",
	} {
		var tbl string
		if err := db.QueryRowContext(ctx,
			`SELECT tablename FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1`, idxName,
		).Scan(&tbl); err != nil {
			t.Fatalf("lookup leaf-local index %s: %v", idxName, err)
		}
		if tbl != "fact_records_code" {
			t.Fatalf("index %s attached to %q, want fact_records_code", idxName, tbl)
		}
	}
}

func explainManifestPartitionQuery(
	t *testing.T, ctx context.Context, db *sql.DB, mode, query string, args []any,
) manifestPartitionPlanMetrics {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("pin explain connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()

	var raw []byte
	if mode == "force_generic_plan" {
		if _, err := conn.ExecContext(ctx, "PREPARE manifest_prune_proof AS "+query); err != nil {
			t.Fatalf("prepare (%s): %v", mode, err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE manifest_prune_proof") }()
		stmt := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE manifest_prune_proof(" + strings.Join(formatSQLParamLiterals(args), ", ") + ")"
		if err := conn.QueryRowContext(ctx, stmt).Scan(&raw); err != nil {
			t.Fatalf("explain execute (%s): %v", mode, err)
		}
	} else {
		execArgs := append([]any{manifestDependencyQueryExecMode}, args...)
		if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, execArgs...).Scan(&raw); err != nil {
			t.Fatalf("explain (%s): %v", mode, err)
		}
	}

	var docs []struct {
		Plan            manifestPartitionExplainNode `json:"Plan"`
		ExecutionTimeMS float64                      `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain JSON (%s): %v\n%s", mode, err, string(raw))
	}

	root := docs[0].Plan
	m := manifestPartitionPlanMetrics{
		execMS:        docs[0].ExecutionTimeMS,
		sharedBuffers: int64(root.SharedHitBlocks + root.SharedReadBlock),
		actualRows:    int64(root.ActualRows),
		rawJSON:       string(raw),
	}
	factRelSet, nonCodeSet, seqSet := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}

	var walk func(n manifestPartitionExplainNode, parentRel string)
	walk = func(n manifestPartitionExplainNode, parentRel string) {
		if strings.Contains(n.IndexCond, "$") || strings.Contains(n.Filter, "$") ||
			strings.Contains(n.HashCond, "$") || strings.Contains(n.JoinFilter, "$") {
			m.hasGenericParam = true
		}
		rel := n.Relation
		if rel == "" && n.NodeType == "Bitmap Index Scan" {
			rel = parentRel
		}
		if strings.HasPrefix(n.Relation, "fact_records") {
			factRelSet[n.Relation] = struct{}{}
			m.totalFactLoops += int64(n.ActualLoops)
			if n.Relation != "fact_records_code" {
				nonCodeSet[n.Relation] = struct{}{}
			}
			if n.NodeType == "Seq Scan" {
				seqSet[n.Relation] = struct{}{}
			}
		}
		if strings.HasPrefix(rel, "fact_records") {
			isIdx := n.NodeType == "Index Scan" || n.NodeType == "Index Only Scan" || n.NodeType == "Bitmap Index Scan"
			if isIdx {
				m.codeScans = append(m.codeScans, fmt.Sprintf("%s(%s cond=%q)", n.NodeType, n.IndexName, n.IndexCond))
			}
			if isIdx && n.IndexName == "fact_records_active_package_dependency_folded_entity_idx" {
				if strings.Contains(n.IndexCond, "package_manager") && strings.Contains(n.IndexCond, "lower(") {
					m.foldedProbeScans++
				} else if strings.Contains(n.IndexCond, "package_manager") {
					m.sbtBranchIdxScans++
				}
			}
			if isIdx && n.IndexName == "fact_records_content_entity_dependency_variable_repo_idx" {
				m.repoIndexScans++
				m.sbtBranchIdxScans++
			}
		}
		nextParent := parentRel
		if n.Relation != "" {
			nextParent = n.Relation
		}
		for _, child := range n.Plans {
			walk(child, nextParent)
		}
	}
	walk(root, "")
	if strings.Contains(m.rawJSON, "$1") || strings.Contains(m.rawJSON, "$2") {
		m.hasGenericParam = true
	}
	m.factRelations = slices.Sorted(maps.Keys(factRelSet))
	m.nonCodeRelations = slices.Sorted(maps.Keys(nonCodeSet))
	m.seqScanRelations = slices.Sorted(maps.Keys(seqSet))
	return m
}

func formatSQLParamLiterals(args []any) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case nil:
			out[i] = "NULL"
		case int:
			out[i] = strconv.Itoa(v)
		case bool:
			out[i] = strconv.FormatBool(v)
		case []string:
			escaped := make([]string, len(v))
			for j, s := range v {
				escaped[j] = `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
			}
			out[i] = "'{" + strings.Join(escaped, ",") + "}'"
		default:
			out[i] = "'" + strings.ReplaceAll(fmt.Sprint(v), "'", "''") + "'"
		}
	}
	return out
}

func assertExceptRowParity(t *testing.T, ctx context.Context, db *sql.DB, label, beforeSQL, afterSQL string, args []any) {
	t.Helper()
	execArgs := append([]any{manifestDependencyQueryExecMode}, args...)
	paritySQL := `
WITH before_rows AS MATERIALIZED (` + beforeSQL + `),
     after_rows AS MATERIALIZED (` + afterSQL + `)
SELECT (SELECT count(*) FROM after_rows),
       (SELECT count(*) FROM (SELECT * FROM before_rows EXCEPT SELECT * FROM after_rows) AS d_before),
       (SELECT count(*) FROM (SELECT * FROM after_rows EXCEPT SELECT * FROM before_rows) AS d_after)`
	var afterCount, beforeOnly, afterOnly int
	if err := db.QueryRowContext(ctx, paritySQL, execArgs...).Scan(&afterCount, &beforeOnly, &afterOnly); err != nil {
		t.Fatalf("%s EXCEPT parity query: %v", label, err)
	}
	if afterCount == 0 {
		t.Fatalf("%s returned 0 rows; parity proof must be non-vacuous", label)
	}
	t.Logf("#13033 EXCEPT parity [%s]: rows=%d before_only=%d after_only=%d", label, afterCount, beforeOnly, afterOnly)
	if beforeOnly != 0 || afterOnly != 0 {
		t.Fatalf("%s EXCEPT parity mismatch: before_only=%d after_only=%d", label, beforeOnly, afterOnly)
	}
}

func runManifestDependencyPartitionPruningLive(t *testing.T) {
	f := openDeltaManifestFixtureWithin(t, 4*time.Minute)
	assertMigratedEightLeafPartitionedSchema(t, f.ctx, f.database)
	f.exec("seed 8-leaf partitioned corpus", manifestPartitionPruneSeed)
	f.exec("vacuum analyze fact_records", "VACUUM ANALYZE fact_records")
	f.exec("analyze supporting tables", "ANALYZE scope_generations; ANALYZE ingestion_scopes")

	for _, fam := range []string{
		"code", "documentation", "cloud_infra", "identity_secrets",
		"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
	} {
		var cnt int
		if err := f.database.QueryRowContext(f.ctx, "SELECT count(*) FROM fact_records_"+fam).Scan(&cnt); err != nil {
			t.Fatalf("count fact_records_%s: %v", fam, err)
		}
		if cnt == 0 {
			t.Fatalf("partition fact_records_%s has 0 rows; every leaf must be populated", fam)
		}
	}

	names := manifestPartitionPruneNames()
	if len(names) < 100 {
		t.Fatalf("requested names = %d, want >= 100", len(names))
	}

	cases := []struct {
		name             string
		query            string
		args             []any
		wantFolded       int
		wantSBTBranchIdx int
		wantRepoIdx      int
	}{
		{"plain", listActivePackageManifestDependencyFactsQuery, []any{[]string{"npm"}, names, nil, "", listFactsByKindPageSize}, 1, 0, 0},
		{"maven_family", listActivePackageManifestDependencyFactsWithSBTQuery, []any{[]string{"gradle", "maven", "sbt"}, names, nil, "", listFactsByKindPageSize}, 1, 1, 0},
		{"repository", listActiveRepositoryManifestDependencyFactsQuery, []any{"pr-001", nil, "", listFactsByKindPageSize, true}, 0, 0, 1},
	}

	for _, tc := range cases {
		for _, mode := range []string{"auto", "force_generic_plan"} {
			after := explainManifestPartitionQuery(t, f.ctx, f.database, mode, tc.query, tc.args)
			beforeSQL, stripped := stripDomainFamilyCodePredicate(tc.query)
			if !stripped {
				t.Fatalf("%s [%s]: stripDomainFamilyCodePredicate did not find %q in shipped query; refusing to skip BEFORE/AFTER proof", tc.name, mode, manifestDomainFamilyCodePredicate)
			}
			before := explainManifestPartitionQuery(t, f.ctx, f.database, mode, beforeSQL, tc.args)
			t.Logf("#13033 PG18 [%s | %s] BEFORE(unpruned): %.3fms buffers=%d rows=%d loops=%d seqScans=%v parts=%v | AFTER(pruned): %.3fms buffers=%d rows=%d loops=%d seqScans=%v parts=%v",
				tc.name, mode,
				before.execMS, before.sharedBuffers, before.actualRows, before.totalFactLoops, before.seqScanRelations, before.factRelations,
				after.execMS, after.sharedBuffers, after.actualRows, after.totalFactLoops, after.seqScanRelations, after.factRelations)
			if len(before.nonCodeRelations) == 0 {
				t.Errorf("%s [%s]: unpruned BEFORE plan scanned zero non-code partitions (parts=%v)", tc.name, mode, before.factRelations)
			}

			if len(after.nonCodeRelations) != 0 {
				t.Errorf("%s [%s]: shipped plan scanned non-code partitions %v (want fact_records_code only)", tc.name, mode, after.nonCodeRelations)
			}
			if !slices.Equal(after.factRelations, []string{"fact_records_code"}) {
				t.Errorf("%s [%s]: shipped plan scanned fact relations %v, want [fact_records_code]", tc.name, mode, after.factRelations)
			}
			if len(after.seqScanRelations) != 0 {
				t.Errorf("%s [%s]: shipped plan used Seq Scan on %v, want zero Seq Scans", tc.name, mode, after.seqScanRelations)
			}
			if tc.wantFolded > 0 && after.foldedProbeScans != tc.wantFolded {
				t.Errorf("%s [%s]: folded-index probe scans = %d, want %d", tc.name, mode, after.foldedProbeScans, tc.wantFolded)
			}
			if tc.wantSBTBranchIdx > 0 && after.sbtBranchIdxScans != tc.wantSBTBranchIdx {
				t.Errorf("%s [%s]: sbt branch code-leaf index scans = %d, want %d (scans=%v)", tc.name, mode, after.sbtBranchIdxScans, tc.wantSBTBranchIdx, after.codeScans)
			}
			if tc.wantRepoIdx > 0 && after.repoIndexScans != tc.wantRepoIdx {
				t.Errorf("%s [%s]: repository-index scans = %d, want %d", tc.name, mode, after.repoIndexScans, tc.wantRepoIdx)
			}
			if mode == "force_generic_plan" && !after.hasGenericParam {
				t.Errorf("%s [%s]: expected generic plan with $N parameter references", tc.name, mode)
			}
		}

		beforeSQL, stripped := stripDomainFamilyCodePredicate(tc.query)
		if !stripped {
			t.Fatalf("%s: stripDomainFamilyCodePredicate did not strip %q; refusing to skip EXCEPT parity proof", tc.name, manifestDomainFamilyCodePredicate)
		}
		assertExceptRowParity(t, f.ctx, f.database, tc.name, beforeSQL, tc.query, tc.args)
		if tc.name == "repository" {
			assertExceptRowParity(t, f.ctx, f.database, "repository_runtime_only", beforeSQL, tc.query, []any{"pr-001", nil, "", listFactsByKindPageSize, false})
		}
	}

	var sbtArtifactRows int
	if err := f.database.QueryRowContext(f.ctx,
		"SELECT count(*) FROM ("+listActivePackageManifestDependencyFactsWithSBTQuery+") AS q WHERE q.payload->'entity_metadata'->>'sbt_binary_artifact' IS NOT NULL",
		manifestDependencyQueryExecMode, []string{"gradle", "maven", "sbt"}, names, nil, "", listFactsByKindPageSize,
	).Scan(&sbtArtifactRows); err != nil {
		t.Fatalf("count maven_family sbt_binary_artifact rows: %v", err)
	}
	if sbtArtifactRows == 0 {
		t.Fatal("maven_family query returned 0 sbt_binary_artifact rows; branch 2 must be non-vacuous")
	}
	t.Logf("#13033 maven_family branch 2 sbt_binary_artifact rows matched: %d", sbtArtifactRows)
}
