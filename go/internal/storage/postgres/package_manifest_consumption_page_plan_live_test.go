// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7663 disposable PostgreSQL 18 plan proof that the backfill page query is an index scan on migration 181's partial index with no sort, sequential scan, or residual filter, with flat buffers from the first to the last page under custom and generic plans. Asserts plan shape and buffers, never wall time; local run 1.7s on postgres 18.6 on 2026-10-15
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

var packageManifestConsumptionAllowedPartitions = map[string]struct{}{
	"fact_records_code":         {},
	"fact_records_supply_chain": {},
}

// TestPackageManifestConsumptionScopeFactsPageUsesBackfillIndexLive runs the
// shipped page and scope-list queries under both custom and generic plans on a
// scope whose manifest facts are a minority alongside decoy rows in non-target
// partitions, and requires partition pruning to ONLY fact_records_code and
// fact_records_supply_chain, an ordered partial-index scan on migration 181's
// per-partition partial index with no sort or sequential scan, and flat buffer
// use from the first page to the last. It asserts plan shape and buffers, never
// wall time.
func TestPackageManifestConsumptionScopeFactsPageUsesBackfillIndexLive(t *testing.T) {
	ctx, database := openPackageManifestConsumptionPageProofDatabase(t)
	seedPackageManifestConsumptionBackfillScope(t, ctx, database)
	const pages = 8
	seedPackageManifestConsumptionPageFacts(t, ctx, database, 0, pages*packageManifestConsumptionKeyBackfillBatchSize)
	seedPackageManifestConsumptionRegistryFacts(t, ctx, database, 3)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'page-fact-' || lpad(i::text, 6, '0') || '-fn', 'sidecar-live-scope', 'sidecar-live-generation',
       'content_entity', 'fn-' || i, 'git', 'fn-' || i, clock_timestamp(), clock_timestamp(), FALSE,
       jsonb_build_object('repo_id', 'repository:sidecar-live', 'entity_type', 'Function', 'entity_name', 'fn' || i),
       fact_domain_family('content_entity')
FROM generate_series(0, 15999) AS i`); err != nil {
		t.Fatalf("seed non-manifest facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'supply-chain-nonreg-' || lpad(i::text, 6, '0'), 'sidecar-live-scope', 'sidecar-live-generation',
       'sbom.component', 'sbom-' || i, 'sbom', 'sbom-' || i, clock_timestamp(), clock_timestamp(), FALSE,
       jsonb_build_object('component', 'comp-' || i),
       fact_domain_family('sbom.component')
FROM generate_series(0, 4999) AS i`); err != nil {
		t.Fatalf("seed non-registry supply_chain facts: %v", err)
	}
	seedPackageManifestConsumptionNonTargetPartitionDecoys(t, ctx, database)
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}

	lateCursor := packageManifestConsumptionPageFactID((pages-1)*packageManifestConsumptionKeyBackfillBatchSize - 1)
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("open plan probe connection: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `SELECT set_config('plan_cache_mode', $1, false)`, mode); err != nil {
			t.Fatalf("set plan_cache_mode %s: %v", mode, err)
		}
		if _, err := conn.ExecContext(ctx, `PREPARE page_probe(text, text, int) AS `+listPackageManifestConsumptionKeyScopeFactsSQL); err != nil {
			t.Fatalf("prepare page query: %v", err)
		}
		buffers := make([]float64, 0, 2)
		for _, cursor := range []string{"", lateCursor} {
			var raw string
			if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE page_probe('sidecar-live-scope', '`+cursor+`', 500)`).Scan(&raw); err != nil {
				t.Fatalf("explain page (%s, cursor %q): %v", mode, cursor, err)
			}
			var explained []struct {
				Plan map[string]any `json:"Plan"`
			}
			if err := json.Unmarshal([]byte(raw), &explained); err != nil || len(explained) != 1 {
				t.Fatalf("decode page plan (%s): %v", mode, err)
			}
			plan := explained[0].Plan
			relations, indexes := assertPackageManifestConsumptionPagePlan(t, mode, cursor, plan, raw)
			hit, _ := plan["Shared Hit Blocks"].(float64)
			read, _ := plan["Shared Read Blocks"].(float64)
			buffers = append(buffers, hit+read)
			t.Logf("%s page cursor=%q buffers=%.0f relations=%v indexes=%v", mode, cursor, hit+read, relations, indexes)
		}
		if _, err := conn.ExecContext(ctx, `DEALLOCATE page_probe`); err != nil {
			t.Fatalf("deallocate page query: %v", err)
		}
		_ = conn.Close()
		first, late := buffers[0], buffers[1]
		if first > 1000 || late > 1000 {
			t.Fatalf("%s page buffers first=%.0f late=%.0f, want each <= 1000 for a 500-row page", mode, first, late)
		}
		if late > first*1.25+8 || first > late*1.25+8 {
			t.Fatalf("%s page buffers first=%.0f late=%.0f, want them flat across the scope", mode, first, late)
		}
		t.Logf("%s page buffers first=%.0f late=%.0f", mode, first, late)
	}

	t.Run("scope_list_prunes_to_code_and_supply_chain", func(t *testing.T) {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			conn, err := database.Conn(ctx)
			if err != nil {
				t.Fatalf("open scope-list plan probe connection: %v", err)
			}
			if _, err := conn.ExecContext(ctx, `SELECT set_config('plan_cache_mode', $1, false)`, mode); err != nil {
				t.Fatalf("set plan_cache_mode %s: %v", mode, err)
			}
			if _, err := conn.ExecContext(ctx, `PREPARE scope_list_probe(text, int) AS `+listPackageManifestConsumptionKeyScopesSQL); err != nil {
				t.Fatalf("prepare scope-list query: %v", err)
			}
			var raw string
			if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE scope_list_probe('', 25)`).Scan(&raw); err != nil {
				t.Fatalf("explain scope-list (%s): %v", mode, err)
			}
			if _, err := conn.ExecContext(ctx, `DEALLOCATE scope_list_probe`); err != nil {
				t.Fatalf("deallocate scope-list query: %v", err)
			}
			_ = conn.Close()

			var explained []struct {
				Plan map[string]any `json:"Plan"`
			}
			if err := json.Unmarshal([]byte(raw), &explained); err != nil || len(explained) != 1 {
				t.Fatalf("decode scope-list plan (%s): %v", mode, err)
			}
			plan := explained[0].Plan
			relations, indexes := assertPackageManifestConsumptionScopeListPlan(t, mode, plan)
			hit, _ := plan["Shared Hit Blocks"].(float64)
			read, _ := plan["Shared Read Blocks"].(float64)
			t.Logf("%s scope-list buffers=%.0f relations=%v indexes=%v", mode, hit+read, relations, indexes)
		}
	})
}

func seedPackageManifestConsumptionNonTargetPartitionDecoys(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	decoys := []struct {
		prefix   string
		factKind string
		source   string
	}{
		{"decoy-doc-", "documentation_document", "documentation"},
		{"decoy-cloud-", "aws_resource", "aws"},
		{"decoy-iam-", "aws_iam_principal", "aws"},
		{"decoy-k8s-", "ci.run", "ci_cd_run"},
		{"decoy-ops-", "incident.record", "pagerduty"},
		{"decoy-red-", "reducer_eshu_search_document", "reducer"},
	}
	for _, d := range decoys {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || lpad(i::text, 4, '0'), 'sidecar-live-scope', 'sidecar-live-generation',
       $2, $1 || i, $3, $1 || i, clock_timestamp(), clock_timestamp(), FALSE,
       '{}'::jsonb, fact_domain_family($2)
FROM generate_series(0, 199) AS i`, d.prefix, d.factKind, d.source); err != nil {
			t.Fatalf("seed non-target partition decoy %s (%s): %v", d.prefix, d.factKind, err)
		}
	}
}

func isPackageManifestConsumptionBackfillIndexName(indexName string) bool {
	return indexName == packageManifestConsumptionBackfillIndexName ||
		strings.HasPrefix(indexName, packageManifestConsumptionBackfillIndexName+"_")
}

func isAllowedPackageManifestConsumptionDomainFamilyFilter(filter any) bool {
	text, ok := filter.(string)
	if !ok {
		return false
	}
	normalized := strings.TrimSpace(text)
	return normalized == "(domain_family = ANY ('{code,supply_chain}'::text[]))" ||
		normalized == "(domain_family = ANY ('{supply_chain,code}'::text[]))"
}

func sortedPlanNames(m map[string]struct{}) []string {
	return slices.Sorted(maps.Keys(m))
}

func assertPackageManifestConsumptionPagePlan(t *testing.T, mode, cursor string, plan map[string]any, raw string) ([]string, []string) {
	t.Helper()
	if rows, _ := plan["Actual Rows"].(float64); rows != float64(packageManifestConsumptionKeyBackfillBatchSize) {
		t.Fatalf("%s page (cursor %q) returned %.0f rows, want %d\nplan=%s", mode, cursor, rows, packageManifestConsumptionKeyBackfillBatchSize, raw)
	}
	usesIndex := false
	relations := map[string]struct{}{}
	indexes := map[string]struct{}{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if rel, ok := node["Relation Name"].(string); ok && rel != "" {
			relations[rel] = struct{}{}
			if _, allowed := packageManifestConsumptionAllowedPartitions[rel]; !allowed {
				t.Fatalf("%s page (cursor %q) scanned unexpected relation %q (want only fact_records_code and fact_records_supply_chain)\nplan=%s", mode, cursor, rel, raw)
			}
		}
		switch node["Node Type"] {
		case "Sort", "Incremental Sort", "Seq Scan", "Bitmap Heap Scan":
			t.Fatalf("%s page (cursor %q) plan has a %v node, want an ordered partial-index scan\nplan=%s", mode, cursor, node["Node Type"], raw)
		case "Index Scan", "Index Only Scan":
			indexName, _ := node["Index Name"].(string)
			if indexName != "" {
				indexes[indexName] = struct{}{}
			}
			if isPackageManifestConsumptionBackfillIndexName(indexName) {
				usesIndex = true
				if filter, filtered := node["Filter"]; filtered && !isAllowedPackageManifestConsumptionDomainFamilyFilter(filter) {
					t.Fatalf("%s page (cursor %q) index scan applies an unexpected residual Filter %v, want at most the domain_family partition recheck\nplan=%s", mode, cursor, filter, raw)
				}
			}
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode)
			}
		}
	}
	walk(plan)
	if !usesIndex {
		t.Fatalf("%s page (cursor %q) plan does not scan %s* (saw indexes %v)", mode, cursor, packageManifestConsumptionBackfillIndexName, sortedPlanNames(indexes))
	}
	gotRelations := sortedPlanNames(relations)
	wantRelations := []string{"fact_records_code", "fact_records_supply_chain"}
	if !slices.Equal(gotRelations, wantRelations) {
		t.Fatalf("%s page (cursor %q) scanned relations %v, want %v", mode, cursor, gotRelations, wantRelations)
	}
	return gotRelations, sortedPlanNames(indexes)
}

func assertPackageManifestConsumptionScopeListPlan(t *testing.T, mode string, plan map[string]any) ([]string, []string) {
	t.Helper()
	if rows, _ := plan["Actual Rows"].(float64); rows != 1 {
		t.Fatalf("%s scope-list returned %.0f rows, want 1", mode, rows)
	}
	relations := map[string]struct{}{}
	indexes := map[string]struct{}{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if rel, ok := node["Relation Name"].(string); ok && rel != "" {
			relations[rel] = struct{}{}
			if _, allowed := packageManifestConsumptionAllowedPartitions[rel]; !allowed {
				t.Fatalf("%s scope-list scanned unexpected relation %q (want only fact_records_code and fact_records_supply_chain)", mode, rel)
			}
		}
		switch node["Node Type"] {
		case "Sort", "Incremental Sort", "Seq Scan", "Bitmap Heap Scan":
			t.Fatalf("%s scope-list plan has a %v node, want ordered partial-index scans", mode, node["Node Type"])
		case "Index Scan", "Index Only Scan":
			if indexName, _ := node["Index Name"].(string); indexName != "" {
				indexes[indexName] = struct{}{}
			}
			if filter, filtered := node["Filter"]; filtered && !isAllowedPackageManifestConsumptionDomainFamilyFilter(filter) {
				t.Fatalf("%s scope-list index scan applies an unexpected residual Filter %v, want at most the domain_family partition recheck", mode, filter)
			}
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode)
			}
		}
	}
	walk(plan)
	gotRelations := sortedPlanNames(relations)
	wantRelations := []string{"fact_records_code", "fact_records_supply_chain"}
	if !slices.Equal(gotRelations, wantRelations) {
		t.Fatalf("%s scope-list scanned relations %v, want %v", mode, gotRelations, wantRelations)
	}
	return gotRelations, sortedPlanNames(indexes)
}
