// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13035 disposable PostgreSQL 18 proof on the real post-524 8-leaf LIST-partitioned fact_records schema verifying single-family/exact-family partition pruning in both plan_cache_mode=auto and force_generic_plan plus 0/0 EXCEPT row parity for factimpact branches, PayloadPageSQL, PayloadPageOrderedSQL, repository catalog, JVM reachability, and Go reachability readers
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
)

type partitionPlanMetrics struct {
	ScannedPartitions []string
	PlannedPartitions []string
	SubplansRemoved   int64
	SharedHitBlocks   int64
	SharedReadBlocks  int64
	ExecutionTimeMs   float64
	PlanningTimeMs    float64
	ActualRows        float64
	IndexNames        []string
	RawJSON           string
}

func explainPreparedPartitionPlan(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	mode string,
	query string,
	sqlLiterals ...string,
) partitionPlanMetrics {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "RESET plan_cache_mode")
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("SET plan_cache_mode = %s: %v", mode, err)
	}
	if _, err := conn.ExecContext(ctx, "PREPARE p13035 AS "+query); err != nil {
		t.Fatalf("PREPARE (%s): %v\nSQL:\n%s", mode, err, query)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "DEALLOCATE p13035")
	}()
	execSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE p13035"
	if len(sqlLiterals) > 0 {
		execSQL += "(" + strings.Join(sqlLiterals, ", ") + ")"
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		t.Fatalf("%s (%s): %v", execSQL, mode, err)
	}
	return parsePartitionPlanMetrics(t, raw)
}

func parsePartitionPlanMetrics(t *testing.T, raw []byte) partitionPlanMetrics {
	t.Helper()
	var top []struct {
		Plan          map[string]any `json:"Plan"`
		PlanningTime  float64        `json:"Planning Time"`
		ExecutionTime float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &top); err != nil || len(top) == 0 {
		t.Fatalf("decode EXPLAIN JSON: %v\n%s", err, string(raw))
	}
	out := partitionPlanMetrics{
		PlanningTimeMs:  top[0].PlanningTime,
		ExecutionTimeMs: top[0].ExecutionTime,
		RawJSON:         string(raw),
	}
	if v, ok := top[0].Plan["Shared Hit Blocks"].(float64); ok {
		out.SharedHitBlocks = int64(v)
	}
	if v, ok := top[0].Plan["Shared Read Blocks"].(float64); ok {
		out.SharedReadBlocks = int64(v)
	}
	if v, ok := top[0].Plan["Actual Rows"].(float64); ok {
		out.ActualRows = v
	}

	scannedSeen := map[string]struct{}{}
	plannedSeen := map[string]struct{}{}
	indexSeen := map[string]struct{}{}

	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if removed, ok := node["Subplans Removed"].(float64); ok {
			out.SubplansRemoved += int64(removed)
		}
		if rel, ok := node["Relation Name"].(string); ok && strings.HasPrefix(rel, "fact_records_") {
			if _, seen := plannedSeen[rel]; !seen {
				plannedSeen[rel] = struct{}{}
				out.PlannedPartitions = append(out.PlannedPartitions, rel)
			}
			loops, _ := node["Actual Loops"].(float64)
			if loops > 0 {
				if _, seen := scannedSeen[rel]; !seen {
					scannedSeen[rel] = struct{}{}
					out.ScannedPartitions = append(out.ScannedPartitions, rel)
				}
			}
		}
		if idx, ok := node["Index Name"].(string); ok && idx != "" {
			if _, seen := indexSeen[idx]; !seen {
				indexSeen[idx] = struct{}{}
				out.IndexNames = append(out.IndexNames, idx)
			}
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if childMap, ok := child.(map[string]any); ok {
					walk(childMap)
				}
			}
		}
	}
	walk(top[0].Plan)
	slices.Sort(out.PlannedPartitions)
	slices.Sort(out.ScannedPartitions)
	slices.Sort(out.IndexNames)
	return out
}

func assertEightLeafPartitionedFactRecords(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	var relkind string
	if err := database.QueryRowContext(ctx, `
		SELECT c.relkind::text
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relname = 'fact_records'
	`).Scan(&relkind); err != nil {
		t.Fatalf("inspect fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (real post-524 8-leaf partitioned table)", relkind)
	}
	rows, err := database.QueryContext(ctx, `
		SELECT child.relname
		FROM pg_inherits i
		JOIN pg_class parent ON parent.oid = i.inhparent
		JOIN pg_class child ON child.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = parent.relnamespace
		WHERE n.nspname = current_schema() AND parent.relname = 'fact_records'
		ORDER BY child.relname
	`)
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
		"fact_records_cloud_infra",
		"fact_records_code",
		"fact_records_documentation",
		"fact_records_identity_secrets",
		"fact_records_kubernetes_runtime",
		"fact_records_operations",
		"fact_records_reducer_derived",
		"fact_records_supply_chain",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("fact_records partitions = %v, want %v", got, want)
	}
}

type seededPartitionCorpus struct {
	pkgID           string
	repoID          string
	goScopeID       string
	goGenID         string
	singleFamilyIDs []string // 150 supply_chain IDs
	mixedFamilyIDs  []string // 200 IDs across 4 families: supply_chain, reducer_derived, kubernetes_runtime, code
	mixedByFamily   map[string][]string
	fileIDs         []string // 50 code file IDs (sorted in byte order)
}

func seedEightLeafPartitionCorpus(t *testing.T, ctx context.Context, database *sql.DB) seededPartitionCorpus {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	seedScope := func(scopeID, genID, sourceSystem, sourceKey string, payload string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, `
			INSERT INTO ingestion_scopes (
				scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, payload,
				observed_at, ingested_at, status, active_generation_id
			) VALUES ($1, 'repository', $2, $3, 'test', $1, $4::jsonb, $5, $5, 'active', $6)
			ON CONFLICT (scope_id) DO NOTHING
		`, scopeID, sourceSystem, sourceKey, payload, now, genID); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `
			INSERT INTO scope_generations (
				generation_id, scope_id, trigger_kind, status,
				observed_at, ingested_at, activated_at
			) VALUES ($1, $2, 'snapshot', 'active', $3, $3, $3)
			ON CONFLICT (generation_id) DO NOTHING
		`, genID, scopeID, now); err != nil {
			t.Fatalf("seed generation %s: %v", genID, err)
		}
	}

	corpus := seededPartitionCorpus{
		pkgID:         "npm://registry.npmjs.org/left-pad",
		repoID:        "repository:r_13035a01",
		goScopeID:     "go-reachability://repository:r_13035a01",
		goGenID:       "gen-go-13035",
		mixedByFamily: map[string][]string{},
	}

	seedScope("scope:git:13035", "gen:git:13035", "git", corpus.repoID, `{"repo_id":"repository:r_13035a01","id":"repository:r_13035a01"}`)
	seedScope("scope:sc:13035", "gen:sc:13035", "osv", "osv:13035", `{}`)
	seedScope("scope:rd:13035", "gen:rd:13035", "reducer", "rd:13035", `{}`)
	seedScope("scope:kr:13035", "gen:kr:13035", "oci", "kr:13035", `{}`)
	seedScope("scope:bg:13035", "gen:bg:13035", "synthetic", "bg:13035", `{}`)
	seedScope(corpus.goScopeID, corpus.goGenID, "scanner_worker", corpus.goScopeID, `{}`)

	// Seed 400 background rows in EVERY one of the 8 partitions so every leaf has real pages & index entries.
	bgKinds := []struct {
		family string
		kind   string
	}{
		{"code", "content"},
		{"documentation", "documentation_document"},
		{"cloud_infra", "aws_resource"},
		{"identity_secrets", "aws_iam_principal"},
		{"kubernetes_runtime", "oci_registry.image_manifest"},
		{"supply_chain", "vulnerability.cve"},
		{"operations", "incident.record"},
		{"reducer_derived", "reducer_workload_identity"},
	}
	for _, bg := range bgKinds {
		if _, err := database.ExecContext(ctx, `
			INSERT INTO fact_records (
				fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
				schema_version, collector_kind, fencing_token, source_confidence,
				source_system, source_fact_key, observed_at, ingested_at,
				is_tombstone, payload, domain_family
			)
			SELECT
				'bg:' || $1 || ':' || lpad(g::text, 5, '0'),
				'scope:bg:13035', 'gen:bg:13035', $2, 'bg:' || $1 || ':' || g::text,
				'1.0.0', 'synthetic', 1, 'observed', 'synthetic', 'bg:' || g::text,
				$3, $3, FALSE, jsonb_build_object('pad', repeat('x', 200), 'n', g), $1
			FROM generate_series(1, 5000) AS g
		`, bg.family, bg.kind, now); err != nil {
			t.Fatalf("seed background rows for %s: %v", bg.family, err)
		}
	}

	insertFact := func(id, scopeID, genID, kind, sourceSystem, payload string) {
		t.Helper()
		fam, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if _, err := database.ExecContext(ctx, `
			INSERT INTO fact_records (
				fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
				schema_version, collector_kind, fencing_token, source_confidence,
				source_system, source_fact_key, observed_at, ingested_at,
				is_tombstone, payload, domain_family
			) VALUES ($1, $2, $3, $4, $5, '1.0.0', 'test', 1, 'observed', $6, $5, $7, $7, FALSE, $8::jsonb, $9)
		`, id, scopeID, genID, kind, "sk:"+id, sourceSystem, now, payload, fam); err != nil {
			t.Fatalf("insert fact %s (%s/%s): %v", id, kind, fam, err)
		}
	}

	// Target repository fact (code)
	insertFact("repo:13035:1", "scope:git:13035", "gen:git:13035", "repository", "git",
		`{"repo_id":"repository:r_13035a01","graph_id":"repository:r_13035a01","remote_url":"https://example.com/org/repo.git"}`)

	// Target JVM file fact (code)
	insertFact("file:jvm:13035:1", "scope:git:13035", "gen:git:13035", "file", "git",
		`{"repo_id":"repository:r_13035a01","relative_path":"src/App.java","parsed_file_data":{"lang":"java","imports":[{"source":"org.apache.logging.log4j.Logger"}]}}`)

	// Target JS/TS file facts (code) for file_repo_id and PayloadPageOrderedSQL
	for i := 1; i <= 50; i++ {
		id := fmt.Sprintf("file:jsts:13035:%04d", i)
		insertFact(id, "scope:git:13035", "gen:git:13035", "file", "git",
			fmt.Sprintf(`{"repo_id":"%s","relative_path":"src/f%04d.ts","language":"typescript","parsed_file_data":{"language":"typescript"}}`, corpus.repoID, i))
		corpus.fileIDs = append(corpus.fileIDs, id)
	}
	slices.Sort(corpus.fileIDs)

	// Target Go reachability facts (supply_chain)
	insertFact("go:mod:13035:1", corpus.goScopeID, corpus.goGenID, chain.VulnerabilityGoModuleEvidenceFactKind, "scanner_worker",
		`{"repository_id":"repository:r_13035a01","module":"example.com/app"}`)
	insertFact("go:call:13035:1", corpus.goScopeID, corpus.goGenID, chain.VulnerabilityGoCallReachabilityFactKind, "scanner_worker",
		`{"repository_id":"repository:r_13035a01","cve_id":"CVE-2026-13035"}`)

	// Target affected_package facts (supply_chain) - 150 rows for single-family PayloadPageSQL + affected_package_package_id
	for i := 1; i <= 150; i++ {
		id := fmt.Sprintf("ap:13035:%04d", i)
		pkg := corpus.pkgID
		if i > 10 {
			pkg = fmt.Sprintf("npm://registry.npmjs.org/other-%04d", i)
		}
		insertFact(id, "scope:sc:13035", "gen:sc:13035", factimpact.KindAffectedPackage, "osv",
			fmt.Sprintf(`{"package_id":"%s","cve_id":"CVE-2026-%05d","purl":"pkg:npm/other-%04d@1.0.0"}`, pkg, i, i))
		corpus.singleFamilyIDs = append(corpus.singleFamilyIDs, id)
	}

	// Mixed-family 200 IDs: 80 supply_chain + 60 reducer_derived + 30 kubernetes_runtime + 30 code
	for i := 1; i <= 80; i++ {
		id := corpus.singleFamilyIDs[i-1]
		corpus.mixedFamilyIDs = append(corpus.mixedFamilyIDs, id)
		corpus.mixedByFamily["supply_chain"] = append(corpus.mixedByFamily["supply_chain"], id)
	}
	for i := 1; i <= 60; i++ {
		id := fmt.Sprintf("rd:13035:%04d", i)
		insertFact(id, "scope:rd:13035", "gen:rd:13035", factimpact.KindPackageConsumption, "reducer",
			fmt.Sprintf(`{"package_id":"%s","repository_id":"%s"}`, corpus.pkgID, corpus.repoID))
		corpus.mixedFamilyIDs = append(corpus.mixedFamilyIDs, id)
		corpus.mixedByFamily["reducer_derived"] = append(corpus.mixedByFamily["reducer_derived"], id)
	}
	for i := 1; i <= 30; i++ {
		id := fmt.Sprintf("kr:13035:%04d", i)
		insertFact(id, "scope:kr:13035", "gen:kr:13035", factimpact.KindOCIImageManifest, "oci",
			fmt.Sprintf(`{"digest":"sha256:%064x"}`, i))
		corpus.mixedFamilyIDs = append(corpus.mixedFamilyIDs, id)
		corpus.mixedByFamily["kubernetes_runtime"] = append(corpus.mixedByFamily["kubernetes_runtime"], id)
	}
	for i := 1; i <= 30; i++ {
		id := corpus.fileIDs[i-1]
		corpus.mixedFamilyIDs = append(corpus.mixedFamilyIDs, id)
		corpus.mixedByFamily["code"] = append(corpus.mixedByFamily["code"], id)
	}
	slices.Sort(corpus.mixedFamilyIDs)

	if _, err := database.ExecContext(ctx, "ANALYZE fact_records, ingestion_scopes, scope_generations"); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}
	return corpus
}

func domainFamilySQLTextArrayLiteral(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}

func TestPayloadPageSQLDomainFamilyMeasurementLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "impact_df_bench", "set ESHU_POSTGRES_DSN to run PayloadPageSQL PG18 measurement")
	assertEightLeafPartitionedFactRecords(t, ctx, database)
	corpus := seedEightLeafPartitionCorpus(t, ctx, database)

	baseSelect := `SELECT
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at, fact.is_tombstone, fact.payload
FROM fact_records AS fact`

	unprunedSQL := baseSelect + "\nWHERE fact.fact_id = ANY($1::text[])"
	optASQL := baseSelect + "\nWHERE fact.fact_id = ANY($1::text[])\n  AND fact.domain_family = ANY($2::text[])"
	optBSQL := baseSelect + "\nWHERE fact.fact_id = ANY($1::text[])\n  AND fact.domain_family = $2"

	unprunedOrdSQL := unprunedSQL + "\nORDER BY convert_to(fact.fact_id, 'UTF8')"
	optAOrdSQL := optASQL + "\nORDER BY convert_to(fact.fact_id, 'UTF8')"
	optBOrdSQL := optBSQL + "\nORDER BY convert_to(fact.fact_id, 'UTF8')"

	for _, mode := range []string{"auto", "force_generic_plan"} {
		// 1. Single-family 150-ID page (supply_chain)
		mUnp := explainPreparedPartitionPlan(t, ctx, database, mode, unprunedSQL, domainFamilySQLTextArrayLiteral(corpus.singleFamilyIDs))
		mOptA := explainPreparedPartitionPlan(t, ctx, database, mode, optASQL, domainFamilySQLTextArrayLiteral(corpus.singleFamilyIDs), "ARRAY['supply_chain']::text[]")
		mOptB := explainPreparedPartitionPlan(t, ctx, database, mode, optBSQL, domainFamilySQLTextArrayLiteral(corpus.singleFamilyIDs), "'supply_chain'::text")
		t.Logf("[SINGLE-FAM 150 IDs][%s] unpruned: scanned=%d planned=%d subplans_removed=%d buf=%d exec=%.3fms plan=%.3fms idx=%v",
			mode, len(mUnp.ScannedPartitions), len(mUnp.PlannedPartitions), mUnp.SubplansRemoved, mUnp.SharedHitBlocks+mUnp.SharedReadBlocks, mUnp.ExecutionTimeMs, mUnp.PlanningTimeMs, mUnp.IndexNames)
		t.Logf("[SINGLE-FAM 150 IDs][%s] optA(ANY): scanned=%d(%v) planned=%d subplans_removed=%d buf=%d exec=%.3fms plan=%.3fms idx=%v",
			mode, len(mOptA.ScannedPartitions), mOptA.ScannedPartitions, len(mOptA.PlannedPartitions), mOptA.SubplansRemoved, mOptA.SharedHitBlocks+mOptA.SharedReadBlocks, mOptA.ExecutionTimeMs, mOptA.PlanningTimeMs, mOptA.IndexNames)
		t.Logf("[SINGLE-FAM 150 IDs][%s] optB(=$2): scanned=%d(%v) planned=%d subplans_removed=%d buf=%d exec=%.3fms plan=%.3fms idx=%v",
			mode, len(mOptB.ScannedPartitions), mOptB.ScannedPartitions, len(mOptB.PlannedPartitions), mOptB.SubplansRemoved, mOptB.SharedHitBlocks+mOptB.SharedReadBlocks, mOptB.ExecutionTimeMs, mOptB.PlanningTimeMs, mOptB.IndexNames)
		if len(mUnp.ScannedPartitions) != 8 {
			t.Errorf("[SINGLE-FAM][%s] unpruned scanned %d partitions (%v), want 8", mode, len(mUnp.ScannedPartitions), mUnp.ScannedPartitions)
		}
		if !slices.Equal(mOptB.ScannedPartitions, []string{"fact_records_supply_chain"}) {
			t.Errorf("[SINGLE-FAM][%s] optB(=$2) scanned %v, want [fact_records_supply_chain]", mode, mOptB.ScannedPartitions)
		}
		if mode == "force_generic_plan" && len(mOptA.ScannedPartitions) != 8 {
			t.Errorf("[SINGLE-FAM][%s] optA(ANY) negative control scanned %d partitions (%v), want 8", mode, len(mOptA.ScannedPartitions), mOptA.ScannedPartitions)
		}

		// 2. Mixed-family 200-ID page (4 families: supply_chain, reducer_derived, kubernetes_runtime, code)
		mMixUnp := explainPreparedPartitionPlan(t, ctx, database, mode, unprunedSQL, domainFamilySQLTextArrayLiteral(corpus.mixedFamilyIDs))
		mMixOptA := explainPreparedPartitionPlan(t, ctx, database, mode, optASQL, domainFamilySQLTextArrayLiteral(corpus.mixedFamilyIDs), "ARRAY['code','kubernetes_runtime','reducer_derived','supply_chain']::text[]")
		var mixOptBBuf int64
		var mixOptBExec, mixOptBPlan float64
		var mixOptBScanned []string
		var mixOptBSubRemoved int64
		for _, fam := range []string{"code", "kubernetes_runtime", "reducer_derived", "supply_chain"} {
			m := explainPreparedPartitionPlan(t, ctx, database, mode, optBSQL, domainFamilySQLTextArrayLiteral(corpus.mixedByFamily[fam]), "'"+fam+"'::text")
			wantLeaf := "fact_records_" + fam
			if !slices.Equal(m.ScannedPartitions, []string{wantLeaf}) {
				t.Errorf("[MIXED-4FAM][%s][%s] optB(=$2) scanned %v, want [%s]", mode, fam, m.ScannedPartitions, wantLeaf)
			}
			mixOptBBuf += m.SharedHitBlocks + m.SharedReadBlocks
			mixOptBExec += m.ExecutionTimeMs
			mixOptBPlan += m.PlanningTimeMs
			mixOptBSubRemoved += m.SubplansRemoved
			mixOptBScanned = append(mixOptBScanned, m.ScannedPartitions...)
		}
		t.Logf("[MIXED-4FAM 200 IDs][%s] unpruned: scanned=%d planned=%d buf=%d exec=%.3fms plan=%.3fms idx=%v",
			mode, len(mMixUnp.ScannedPartitions), len(mMixUnp.PlannedPartitions), mMixUnp.SharedHitBlocks+mMixUnp.SharedReadBlocks, mMixUnp.ExecutionTimeMs, mMixUnp.PlanningTimeMs, mMixUnp.IndexNames)
		t.Logf("[MIXED-4FAM 200 IDs][%s] optA(ANY 1-stmt): scanned=%d(%v) planned=%d subplans_removed=%d buf=%d exec=%.3fms plan=%.3fms idx=%v",
			mode, len(mMixOptA.ScannedPartitions), mMixOptA.ScannedPartitions, len(mMixOptA.PlannedPartitions), mMixOptA.SubplansRemoved, mMixOptA.SharedHitBlocks+mMixOptA.SharedReadBlocks, mMixOptA.ExecutionTimeMs, mMixOptA.PlanningTimeMs, mMixOptA.IndexNames)
		t.Logf("[MIXED-4FAM 200 IDs][%s] optB(=$2 4-stmts): scanned=%d(%v) subplans_removed=%d total_buf=%d total_exec=%.3fms total_plan=%.3fms",
			mode, len(mixOptBScanned), mixOptBScanned, mixOptBSubRemoved, mixOptBBuf, mixOptBExec, mixOptBPlan)

		// 3. Ordered file fold 50-ID page (always single-family 'code')
		mOrdUnp := explainPreparedPartitionPlan(t, ctx, database, mode, unprunedOrdSQL, domainFamilySQLTextArrayLiteral(corpus.fileIDs))
		mOrdOptA := explainPreparedPartitionPlan(t, ctx, database, mode, optAOrdSQL, domainFamilySQLTextArrayLiteral(corpus.fileIDs), "ARRAY['code']::text[]")
		mOrdOptB := explainPreparedPartitionPlan(t, ctx, database, mode, optBOrdSQL, domainFamilySQLTextArrayLiteral(corpus.fileIDs), "'code'::text")
		t.Logf("[ORDERED-FILE 50 IDs][%s] unpruned: scanned=%d buf=%d exec=%.3fms | optA(ANY): scanned=%d subplans_removed=%d buf=%d exec=%.3fms | optB(=$2): scanned=%d subplans_removed=%d buf=%d exec=%.3fms",
			mode,
			len(mOrdUnp.ScannedPartitions), mOrdUnp.SharedHitBlocks+mOrdUnp.SharedReadBlocks, mOrdUnp.ExecutionTimeMs,
			len(mOrdOptA.ScannedPartitions), mOrdOptA.SubplansRemoved, mOrdOptA.SharedHitBlocks+mOrdOptA.SharedReadBlocks, mOrdOptA.ExecutionTimeMs,
			len(mOrdOptB.ScannedPartitions), mOrdOptB.SubplansRemoved, mOrdOptB.SharedHitBlocks+mOrdOptB.SharedReadBlocks, mOrdOptB.ExecutionTimeMs)
		if !slices.Equal(mOrdOptB.ScannedPartitions, []string{"fact_records_code"}) {
			t.Errorf("[ORDERED-FILE][%s] optB(=$2) scanned %v, want [fact_records_code]", mode, mOrdOptB.ScannedPartitions)
		}
	}
}

func TestImpactReadersPartitionPruningLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "impact_df_prune", "set ESHU_POSTGRES_DSN to run live PG18 partition-pruning proof")
	assertEightLeafPartitionedFactRecords(t, ctx, database)
	corpus := seedEightLeafPartitionCorpus(t, ctx, database)

	branchByName := func(name string) factimpact.Branch {
		t.Helper()
		for _, b := range factimpact.Branches() {
			if b.Name == name {
				return b
			}
		}
		t.Fatalf("branch %s not found", name)
		return factimpact.Branch{}
	}
	protectedBranchByName := func(t *testing.T, name string) factimpact.Branch {
		t.Helper()
		for _, b := range factimpact.ProtectedStaticBranches() {
			if b.Name == name {
				return b
			}
		}
		t.Fatalf("protected branch %s not found", name)
		return factimpact.Branch{}
	}

	cases := []struct {
		name           string
		query          string
		unprunedQuery  string
		args           []string
		wantPartitions []string
		checkExcept    bool
	}{
		{
			name:           "affected_package_package_id",
			query:          branchByName(factimpact.BranchAffectedPackagePackageID).SQL,
			unprunedQuery:  strings.ReplaceAll(branchByName(factimpact.BranchAffectedPackagePackageID).SQL, "fact.domain_family = 'supply_chain'\n      AND ", ""),
			args:           []string{domainFamilySQLTextArrayLiteral([]string{corpus.pkgID})},
			wantPartitions: []string{"fact_records_supply_chain"},
			checkExcept:    true,
		},
		{
			name:           "file_repo_id",
			query:          branchByName("file_repo_id").SQL,
			unprunedQuery:  strings.ReplaceAll(strings.ReplaceAll(branchByName("file_repo_id").SQL, "WHERE fact.domain_family = 'code'\n          AND ", "WHERE "), "WHERE fact.domain_family = 'code'\n      AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral([]string{corpus.repoID})},
			wantPartitions: []string{"fact_records_code"},
			checkExcept:    true,
		},
		{
			name:           "PayloadPageSQL",
			query:          factimpact.PayloadPageSQL,
			unprunedQuery:  strings.ReplaceAll(factimpact.PayloadPageSQL, "WHERE fact.domain_family = $2\n  AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral(corpus.singleFamilyIDs), "'supply_chain'::text"},
			wantPartitions: []string{"fact_records_supply_chain"},
			checkExcept:    true,
		},
		{
			name:           "PayloadPageOrderedSQL",
			query:          factimpact.PayloadPageOrderedSQL,
			unprunedQuery:  strings.ReplaceAll(factimpact.PayloadPageOrderedSQL, "WHERE fact.domain_family = $2\n  AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral(corpus.fileIDs), "'code'::text"},
			wantPartitions: []string{"fact_records_code"},
			checkExcept:    true,
		},
		{
			name:           "repository_catalog",
			query:          listActiveRepositoryFactsQuery,
			unprunedQuery:  strings.ReplaceAll(listActiveRepositoryFactsQuery, "WHERE fact.domain_family = 'code'\n  AND ", "WHERE "),
			args:           []string{"NULL::timestamptz", "''::text", "500"},
			wantPartitions: []string{"fact_records_code"},
			checkExcept:    true,
		},
		{
			name:           "jvm_reachability",
			query:          listActiveJVMReachabilityFactsQuery,
			unprunedQuery:  strings.ReplaceAll(listActiveJVMReachabilityFactsQuery, "WHERE fact.domain_family = 'code'\n  AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral([]string{corpus.repoID}), "ARRAY['org.apache.logging.log4j']::text[]", "NULL::timestamptz", "''::text", "500"},
			wantPartitions: []string{"fact_records_code"},
			checkExcept:    true,
		},
		{
			name:           "go_reachability",
			query:          listActiveGoReachabilityFactsQuery,
			unprunedQuery:  strings.ReplaceAll(listActiveGoReachabilityFactsQuery, "WHERE fact.domain_family = 'supply_chain'\n  AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral([]string{corpus.goScopeID}), domainFamilySQLTextArrayLiteral([]string{corpus.goGenID}), domainFamilySQLTextArrayLiteral(goReachabilityEvidenceKinds())},
			wantPartitions: []string{"fact_records_supply_chain"},
			checkExcept:    true,
		},
		{
			name:           "protected_static_file_repo_id",
			query:          protectedBranchByName(t, "file_repo_id").SQL,
			unprunedQuery:  strings.ReplaceAll(strings.ReplaceAll(protectedBranchByName(t, "file_repo_id").SQL, "WHERE fact.domain_family = 'code'\n          AND ", "WHERE "), "WHERE fact.domain_family = 'code'\n      AND ", "WHERE "),
			args:           []string{domainFamilySQLTextArrayLiteral([]string{corpus.repoID})},
			wantPartitions: []string{"fact_records_code"},
			checkExcept:    true,
		},
		{
			name:           "protected_static_repository_scope",
			query:          protectedBranchByName(t, "repository_scope").SQL,
			unprunedQuery:  strings.ReplaceAll(protectedBranchByName(t, "repository_scope").SQL, "      AND fact.domain_family = 'reducer_derived'\n", ""),
			args:           []string{"ARRAY['scope:rd:13035']::text[]", "ARRAY['gen:rd:13035']::text[]"},
			wantPartitions: []string{"fact_records_reducer_derived"},
			checkExcept:    true,
		},
	}

	// Prove foreign_key_guard prunes out the 4 non-matching partitions (cloud_infra,
	// documentation, identity_secrets, operations) in both auto and force_generic_plan.
	guardBranch := branchByName(factimpact.BranchForeignKeyGuard)
	guardArgs := make([]string, len(guardBranch.Params))
	for i := range guardBranch.Params {
		guardArgs[i] = "ARRAY['nonexistent-guard-key']::text[]"
	}
	wantGuardPartitions := []string{
		"fact_records_code",
		"fact_records_kubernetes_runtime",
		"fact_records_reducer_derived",
		"fact_records_supply_chain",
	}
	for _, mode := range []string{"auto", "force_generic_plan"} {
		m := explainPreparedPartitionPlan(t, ctx, database, mode, guardBranch.SQL, guardArgs...)
		t.Logf("[foreign_key_guard][%s] scanned=%v planned=%v subplans_removed=%d rows=%.0f buf=%d exec=%.3fms plan=%.3fms",
			mode, m.ScannedPartitions, m.PlannedPartitions, m.SubplansRemoved,
			m.ActualRows, m.SharedHitBlocks+m.SharedReadBlocks, m.ExecutionTimeMs, m.PlanningTimeMs)
		if !slices.Equal(m.ScannedPartitions, wantGuardPartitions) {
			t.Errorf("foreign_key_guard [%s]: scanned partitions = %v, want %v", mode, m.ScannedPartitions, wantGuardPartitions)
		}
	}

	for _, tc := range cases {
		for _, mode := range []string{"auto", "force_generic_plan"} {
			m := explainPreparedPartitionPlan(t, ctx, database, mode, tc.query, tc.args...)
			t.Logf("[%s][%s] scanned=%v planned=%v subplans_removed=%d rows=%.0f buf=%d exec=%.3fms plan=%.3fms idx=%v",
				tc.name, mode, m.ScannedPartitions, m.PlannedPartitions, m.SubplansRemoved,
				m.ActualRows, m.SharedHitBlocks+m.SharedReadBlocks, m.ExecutionTimeMs, m.PlanningTimeMs, m.IndexNames)
			if !slices.Equal(m.ScannedPartitions, tc.wantPartitions) {
				t.Errorf("%s [%s]: scanned partitions = %v, want %v (0 non-matching partitions)", tc.name, mode, m.ScannedPartitions, tc.wantPartitions)
			}
		}
		if tc.checkExcept {
			assertExceptZeroZeroParity(t, ctx, database, tc.name, tc.query, tc.unprunedQuery, tc.args)
		}
	}

	// End-to-end production FactStore reads on the migrated 8-leaf partitioned schema.
	store := NewFactStore(SQLDB{DB: database})
	impactRows, truncated, err := store.ListActiveSupplyChainImpactFacts(ctx, supplychaincore.SupplyChainImpactFactFilter{
		PackageIDs:        []string{corpus.pkgID},
		FileRepositoryIDs: []string{corpus.repoID},
	})
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFacts(): %v", err)
	}
	if truncated {
		t.Fatalf("ListActiveSupplyChainImpactFacts() truncated = true, want false")
	}
	if len(impactRows) < 10+60+50 {
		t.Fatalf("ListActiveSupplyChainImpactFacts() returned %d rows, want >= 120 (10 affected_package + 60 package_consumption + 50 files)", len(impactRows))
	}

	repoRows, err := store.ListActiveRepositoryFacts(ctx)
	if err != nil || len(repoRows) != 1 || repoRows[0].FactID != "repo:13035:1" {
		t.Fatalf("ListActiveRepositoryFacts() = (%d rows, %v), want [repo:13035:1]", len(repoRows), err)
	}
	jvmRows, err := store.ListActiveJVMReachabilityFacts(ctx, supplychaincore.JVMReachabilityFactFilter{
		RepositoryIDs: []string{corpus.repoID},
		APIPackages:   []string{"org.apache.logging.log4j"},
	})
	if err != nil || len(jvmRows) != 1 || jvmRows[0].FactID != "file:jvm:13035:1" {
		t.Fatalf("ListActiveJVMReachabilityFacts() = (%d rows, %v), want [file:jvm:13035:1]", len(jvmRows), err)
	}
	goRows, err := store.ListActiveGoReachabilityFacts(ctx, supplychaincore.GoReachabilityFactFilter{
		RepositoryIDs: []string{corpus.repoID},
	})
	if err != nil || len(goRows) != 2 {
		t.Fatalf("ListActiveGoReachabilityFacts() = (%d rows, %v), want 2 rows", len(goRows), err)
	}
}

func assertExceptZeroZeroParity(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	name string,
	prunedSQL string,
	unprunedSQL string,
	sqlLiterals []string,
) {
	t.Helper()
	if prunedSQL == unprunedSQL {
		t.Fatalf("%s: unprunedSQL matched prunedSQL; predicate strip failed", name)
	}
	// Substitute $N parameters with their SQL literals for direct EXCEPT ALL
	// comparison in a single read-only query.
	bind := func(q string, lits []string) string {
		out := q
		for i := len(lits); i >= 1; i-- {
			token := fmt.Sprintf("$%d", i)
			// Strip optional trailing type cast on parameter when literal already carries cast.
			for _, cast := range []string{"::text[]", "::timestamptz", "::text"} {
				out = strings.ReplaceAll(out, token+cast, lits[i-1])
			}
			out = strings.ReplaceAll(out, token, lits[i-1])
		}
		return out
	}
	// For PayloadPageSQL/PayloadPageOrderedSQL the unpruned twin drops $2.
	unprunedLits := sqlLiterals
	if !strings.Contains(unprunedSQL, "$2") && len(sqlLiterals) >= 2 {
		unprunedLits = sqlLiterals[:1]
	}
	pSQL := bind(prunedSQL, sqlLiterals)
	uSQL := bind(unprunedSQL, unprunedLits)

	// Project to fact_id (or all columns via row_to_json) so ORDER BY inside subqueries works cleanly.
	paritySQL := fmt.Sprintf(`
		WITH pruned AS (SELECT row_to_json(t)::text AS r FROM (%s) AS t),
		     unpruned AS (SELECT row_to_json(t)::text AS r FROM (%s) AS t)
		SELECT
		  (SELECT count(*) FROM (SELECT r FROM pruned EXCEPT ALL SELECT r FROM unpruned) AS p_minus_u),
		  (SELECT count(*) FROM (SELECT r FROM unpruned EXCEPT ALL SELECT r FROM pruned) AS u_minus_p)
	`, pSQL, uSQL)
	var pMinusU, uMinusP int64
	if err := database.QueryRowContext(ctx, paritySQL).Scan(&pMinusU, &uMinusP); err != nil {
		t.Fatalf("%s EXCEPT ALL parity query: %v", name, err)
	}
	t.Logf("[%s] EXCEPT ALL parity: pruned-unpruned=%d unpruned-pruned=%d", name, pMinusU, uMinusP)
	if pMinusU != 0 || uMinusP != 0 {
		t.Errorf("%s EXCEPT ALL parity mismatch: pruned-unpruned=%d unpruned-pruned=%d, want 0/0", name, pMinusU, uMinusP)
	}
}
