// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920/#11944 disposable PostgreSQL 18.7 proof on the full post-524 LIST-partitioned fact_records schema (all 8 fact_records_* leaves seeded with 1,000 padded rows each plus target facts) proving exact 8->1 partition pruning (ActualLoops > 0) with strictly lower root shared buffer hits under both force_custom_plan and force_generic_plan plus exact bidirectional EXCEPT ALL 0/0 parity across live Kubernetes pod-template identity, OCI candidate explanation, SBOM attestation attachments/aggregates, service-catalog correlations/local descriptors, and SSM host inventory active facts; reads ESHU_POSTGRES_DSN with its disposable opt-in
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type runtimePruningPlanDoc struct {
	PlanningTime  float64                `json:"Planning Time"`
	ExecutionTime float64                `json:"Execution Time"`
	Plan          runtimePruningPlanNode `json:"Plan"`
}

type runtimePruningPlanNode struct {
	NodeType     string                   `json:"Node Type"`
	RelationName string                   `json:"Relation Name"`
	ActualLoops  float64                  `json:"Actual Loops"`
	SharedHit    int64                    `json:"Shared Hit Blocks"`
	Plans        []runtimePruningPlanNode `json:"Plans"`
}

type runtimePruningExplainStats struct {
	Leaves        []string
	RootSharedHit int64
	PlanningMS    float64
	ExecutionMS   float64
}

var stripRuntimeDomainFamilyRE = regexp.MustCompile(
	`(?i)(?:\s+AND\s+(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'|\b(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'\s+AND\s+)`,
)

func stripRuntimeDomainFamilyPredicates(query string) string {
	return stripRuntimeDomainFamilyRE.ReplaceAllString(query, "")
}

func collectRuntimeExecutedLeaves(node runtimePruningPlanNode, seen map[string]bool) {
	if strings.HasPrefix(node.RelationName, "fact_records_") && node.ActualLoops > 0 {
		seen[node.RelationName] = true
	}
	for _, child := range node.Plans {
		collectRuntimeExecutedLeaves(child, seen)
	}
}

func prepareRuntimeStatementSQL(t *testing.T, name, statement string, args []any) string {
	t.Helper()
	stmt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(statement), ";"))
	if len(args) == 0 {
		return "PREPARE " + name + " AS " + stmt
	}
	types := make([]string, 0, len(args))
	for i, arg := range args {
		switch arg.(type) {
		case string:
			types = append(types, "text")
		case int:
			types = append(types, "integer")
		case bool:
			types = append(types, "boolean")
		case *array.StringArray:
			types = append(types, "text[]")
		default:
			t.Fatalf("PREPARE %s arg $%d unsupported type %T", name, i+1, arg)
		}
	}
	return "PREPARE " + name + "(" + strings.Join(types, ", ") + ") AS " + stmt
}

func executeRuntimeStatementSQL(t *testing.T, name string, args []any) string {
	t.Helper()
	if len(args) == 0 {
		return "EXECUTE " + name
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	literals := make([]string, 0, len(args))
	for _, arg := range args {
		switch v := arg.(type) {
		case string:
			literals = append(literals, quote(v))
		case int:
			literals = append(literals, fmt.Sprintf("%d", v))
		case bool:
			literals = append(literals, fmt.Sprintf("%t", v))
		case driver.Valuer:
			val, err := v.Value()
			if err != nil {
				t.Fatalf("render array arg: %v", err)
			}
			if val == nil {
				literals = append(literals, "NULL")
				continue
			}
			s, ok := val.(string)
			if !ok {
				t.Fatalf("array arg rendered as %T, want string", val)
			}
			literals = append(literals, quote(s))
		default:
			t.Fatalf("EXECUTE %s unsupported type %T", name, arg)
		}
	}
	return "EXECUTE " + name + "(" + strings.Join(literals, ", ") + ")"
}

func explainRuntimePreparedPlan(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	planMode string,
	query string,
	args []any,
) runtimePruningExplainStats {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx (%s/%s): %v", stmtName, planMode, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	if _, err := tx.ExecContext(ctx, prepareRuntimeStatementSQL(t, stmtName, query, args)); err != nil {
		t.Fatalf("prepare %s (%s): %v", stmtName, planMode, err)
	}
	defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	execSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + executeRuntimeStatementSQL(t, stmtName, args)
	var raw []byte
	if err := tx.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		t.Fatalf("explain %s (%s): %v", stmtName, planMode, err)
	}
	var docs []runtimePruningPlanDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("unmarshal explain JSON (%s/%s): len=%d err=%v", stmtName, planMode, len(docs), err)
	}
	seen := make(map[string]bool)
	collectRuntimeExecutedLeaves(docs[0].Plan, seen)
	leaves := make([]string, 0, len(seen))
	for leaf := range seen {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	return runtimePruningExplainStats{
		Leaves:        leaves,
		RootSharedHit: docs[0].Plan.SharedHit,
		PlanningMS:    docs[0].PlanningTime,
		ExecutionMS:   docs[0].ExecutionTime,
	}
}

func assertRuntimeBidirectionalExceptParity(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label string,
	beforeSQL string,
	afterSQL string,
	args []any,
) int64 {
	t.Helper()
	bTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(beforeSQL), ";"))
	aTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(afterSQL), ";"))
	paritySQL := fmt.Sprintf(`
SELECT
  (SELECT COUNT(*) FROM (%s) AS _b_cnt),
  (SELECT COUNT(*) FROM (%s) AS _a_cnt),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_b)::text FROM (%s) AS _b
    EXCEPT ALL
    SELECT row_to_json(_a)::text FROM (%s) AS _a
  ) AS _b_minus_a),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_a)::text FROM (%s) AS _a
    EXCEPT ALL
    SELECT row_to_json(_b)::text FROM (%s) AS _b
  ) AS _a_minus_b)`, bTrim, aTrim, bTrim, aTrim, aTrim, bTrim)
	var beforeCount, afterCount, bMinusA, aMinusB int64
	if err := db.QueryRowContext(ctx, paritySQL, args...).Scan(&beforeCount, &afterCount, &bMinusA, &aMinusB); err != nil {
		t.Fatalf("%s EXCEPT ALL parity query failed: %v", label, err)
	}
	if bMinusA != 0 || aMinusB != 0 || beforeCount != afterCount {
		t.Fatalf("%s parity mismatch: before=%d after=%d (before EXCEPT after)=%d (after EXCEPT before)=%d",
			label, beforeCount, afterCount, bMinusA, aMinusB)
	}
	if afterCount == 0 {
		t.Fatalf("%s returned 0 rows; positive parity case is vacuous", label)
	}
	t.Logf("PARITY | %-36s | rows=%d | EXCEPT=%d/%d", label, afterCount, bMinusA, aMinusB)
	return afterCount
}

func seedRuntimePruningPartitionedCorpus(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	scopes := []struct {
		scopeID, scopeKind, sourceSystem, sourceKey, collectorKind, genID string
	}{
		{"git-repository-scope:repository:repo-rt", "repository", "git", "repository:repo-rt", "git", "gen:repo-rt"},
		{"scope:rt:docs", "documentation", "docs", "docs:rt", "docs", "gen:docs-rt"},
		{"scope:rt:aws", "cloud_account", "aws", "aws:123456789012", "aws", "gen:aws-rt"},
		{"scope:rt:iam", "cloud_account", "aws", "aws:iam:rt", "aws_iam", "gen:iam-rt"},
		{"scope:rt:k8s", "cluster", "kubernetes_live", "cluster:rt", "kubernetes_live", "gen:k8s-rt"},
		{"oci-registry://registry.example/team/app", "container_registry_repository", "oci_registry", "oci-registry://registry.example/team/app", "oci_registry", "gen:oci-rt"},
		{"scope:rt:supply", "sbom", "sbom", "sbom:rt", "sbom", "gen:supply-rt"},
		{"scope:rt:ops", "operations", "incident", "ops:rt", "incident", "gen:ops-rt"},
		{"scope:rt:reducer", "reducer", "reducer", "reducer:rt", "reducer", "gen:reducer-rt"},
	}
	for _, sc := range scopes {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $4, $5, $1, $6, $6, 'active', $7, '{}'::jsonb)`,
			sc.scopeID, sc.scopeKind, sc.sourceSystem, sc.sourceKey, sc.collectorKind, now, sc.genID); err != nil {
			t.Fatalf("seed scope %s: %v", sc.scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
			sc.genID, sc.scopeID, now); err != nil {
			t.Fatalf("seed gen %s: %v", sc.genID, err)
		}
	}

	// Seed 1,000 padded background rows per leaf across all 8 domain families
	// (8,000 rows total) so BEFORE vs AFTER plans reflect multi-page partition
	// elimination rather than single-page micro fixtures.
	bulkLeaves := []struct {
		family, kind, scopeID, genID, sourceSystem string
	}{
		{"code", "file", "git-repository-scope:repository:repo-rt", "gen:repo-rt", "git"},
		{"documentation", "documentation_document", "scope:rt:docs", "gen:docs-rt", "docs"},
		{"cloud_infra", "aws_resource", "scope:rt:aws", "gen:aws-rt", "aws"},
		{"identity_secrets", "aws_iam_principal", "scope:rt:iam", "gen:iam-rt", "aws_iam"},
		{"kubernetes_runtime", "kubernetes_live.namespace", "scope:rt:k8s", "gen:k8s-rt", "kubernetes_live"},
		{"supply_chain", "sbom.component", "scope:rt:supply", "gen:supply-rt", "sbom"},
		{"operations", "incident.record", "scope:rt:ops", "gen:ops-rt", "incident"},
		{"reducer_derived", "reducer_workload_identity", "scope:rt:reducer", "gen:reducer-rt", "reducer"},
	}
	for _, leaf := range bulkLeaves {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || '-bg-' || g, $3, $4, $2, $1,
       $1 || '-bg-' || g, '1.0.0', $5, 1, 'observed',
       $5, $1 || '-bg-' || g, $6, $6, FALSE,
       jsonb_build_object('seq', g, 'pad', repeat('x', 256))
FROM generate_series(1, 1000) AS g`,
			leaf.family, leaf.kind, leaf.scopeID, leaf.genID, leaf.sourceSystem, now); err != nil {
			t.Fatalf("seed bulk leaf %s: %v", leaf.family, err)
		}
	}

	insertFact := func(factID, scopeID, genID, kind, sourceSystem string, tombstone bool, payload map[string]any) {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", factID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', $5, 1, 'observed', $5, $1, $6, $6, $7, $8::jsonb)`,
			factID, scopeID, genID, kind, sourceSystem, now, tombstone, string(body)); err != nil {
			t.Fatalf("insert fact %s (%s): %v", factID, kind, err)
		}
	}

	// Positive target facts (plus tombstones to verify parity preserves filtering).
	insertFact("rt:k8s:pod:1", "scope:rt:k8s", "gen:k8s-rt", factschema.FactKindKubernetesLivePodTemplate, "kubernetes_live", false, map[string]any{
		"cluster_id":             "cluster:prod",
		"object_id":              "apps/v1/deployments/prod/api",
		"group_version_resource": "apps/v1/deployments",
		"ready_replicas":         2,
		"annotations":            map[string]any{"argocd.argoproj.io/tracking-id": "app-rt:apps/Deployment:prod/api"},
		"image_refs":             []string{"sha256:rt12920digest"},
	})
	insertFact("rt:k8s:pod:tomb", "scope:rt:k8s", "gen:k8s-rt", factschema.FactKindKubernetesLivePodTemplate, "kubernetes_live", true, map[string]any{
		"cluster_id":  "cluster:prod",
		"object_id":   "apps/v1/deployments/prod/api-tomb",
		"annotations": map[string]any{"argocd.argoproj.io/tracking-id": "app-rt:apps/Deployment:prod/api"},
		"image_refs":  []string{"sha256:rt12920digest"},
	})
	insertFact("rt:oci:warn:1", "oci-registry://registry.example/team/app", "gen:oci-rt", "oci_registry.warning", "oci_registry", false, map[string]any{
		"repository_id": "oci-registry://registry.example/team/app",
		"warning_code":  "manifest_not_found",
		"digest":        "sha256:rt12920digest",
	})
	insertFact("rt:sbom:att:1", "scope:rt:reducer", "gen:reducer-rt", "reducer_sbom_attestation_attachment", "reducer", false, map[string]any{
		"subject_digest":    "sha256:rt12920digest",
		"document_id":       "doc:rt:1",
		"document_digest":   "sha256:docrt1",
		"attachment_status": "attached_verified",
		"artifact_kind":     "sbom",
		"repository_ids":    []string{"repository:repo-rt"},
		"workload_ids":      []string{"workload:rt"},
		"service_ids":       []string{"service:rt"},
	})
	insertFact("rt:cat:corr:1", "scope:rt:reducer", "gen:reducer-rt", "reducer_service_catalog_correlation", "reducer", false, map[string]any{
		"provider":         "backstage",
		"entity_ref":       "component:default/api",
		"display_name":     "api",
		"repository_id":    "repository:repo-rt",
		"service_id":       "service:rt",
		"workload_id":      "workload:rt",
		"owner_ref":        "group:default/platform",
		"outcome":          "exact",
		"drift_status":     "aligned",
		"canonical_writes": 1,
	})
	insertFact("rt:cat:local:1", "git-repository-scope:repository:repo-rt", "gen:repo-rt", facts.ServiceCatalogEntityFactKind, "git", false, map[string]any{
		"provider":   "backstage",
		"entity_ref": "component:default/api",
	})
	insertFact("rt:ssm:plat:1", "scope:rt:aws", "gen:aws-rt", "aws_ssm_host_platform", "aws", false, map[string]any{
		"partition":        "aws",
		"account_id":       "123456789012",
		"region":           "us-east-1",
		"instance_id":      "i-0123456789abcdef0",
		"platform_name":    "Ubuntu",
		"platform_version": "24.04",
	})
	insertFact("rt:ssm:app:1", "scope:rt:aws", "gen:aws-rt", "aws_ssm_host_application", "aws", false, map[string]any{
		"partition":   "aws",
		"account_id":  "123456789012",
		"region":      "us-east-1",
		"instance_id": "i-0123456789abcdef0",
		"name":        "openssl",
		"version":     "3.0.13",
	})

	for _, tbl := range []string{"fact_records", "ingestion_scopes", "scope_generations"} {
		if _, err := db.ExecContext(ctx, "ANALYZE "+tbl); err != nil {
			t.Fatalf("ANALYZE %s: %v", tbl, err)
		}
	}
}

// TestRuntimeDomainFamilyPartitionPruningLive proves #12920/#11944 partition
// pruning on live PostgreSQL 18.7 across the Wave 45A runtime, deployment,
// SBOM, service-catalog, SSM host inventory, and OCI explanation readers.
func TestRuntimeDomainFamilyPartitionPruningLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
		},
	)

	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass('fact_records')`).Scan(&relkind); err != nil {
		t.Fatalf("check fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (post-524 LIST partitioned)", relkind)
	}
	var childCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_inherits WHERE inhparent = to_regclass('fact_records')`).Scan(&childCount); err != nil {
		t.Fatalf("count fact_records child partitions: %v", err)
	}
	if childCount != 8 {
		t.Fatalf("fact_records child partitions = %d, want 8", childCount)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seedRuntimePruningPartitionedCorpus(t, ctx, db, now)

	var totalRows int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records`).Scan(&totalRows); err != nil {
		t.Fatalf("count fact_records: %v", err)
	}
	if totalRows < 8000 {
		t.Fatalf("seeded fact_records rows = %d, want >= 8000", totalRows)
	}

	ssmSQL, ssmArgs := buildSSMHostActiveFactsSQL(ssmHostInventoryFilter{AllScopes: true, Limit: 10})
	emptyArr := array.Of([]string{})

	cases := []struct {
		name     string
		query    string
		args     []any
		wantLeaf string
	}{
		{
			name:  "live_k8s_pod_template_exists",
			query: deployment.HasLiveKubernetesPodTemplateIdentityQuery,
			args: []any{
				factschema.FactKindKubernetesLivePodTemplate,
				"argocd.argoproj.io/tracking-id",
				"app-rt:apps/Deployment:prod/api",
				false,
				array.Of([]string{"sha256:rt12920digest"}),
			},
			wantLeaf: "fact_records_kubernetes_runtime",
		},
		{
			name:  "live_k8s_pod_template_list",
			query: deployment.ListLiveKubernetesPodTemplateIdentityMatchesQuery,
			args: []any{
				factschema.FactKindKubernetesLivePodTemplate,
				"argocd.argoproj.io/tracking-id",
				"app-rt:apps/Deployment:prod/api",
				false,
				array.Of([]string{"sha256:rt12920digest"}),
				25,
			},
			wantLeaf: "fact_records_kubernetes_runtime",
		},
		{
			name:     "oci_image_candidate_explanation",
			query:    explainContainerImageCandidateQuery,
			args:     []any{"oci-registry://registry.example/team/app"},
			wantLeaf: "fact_records_kubernetes_runtime",
		},
		{
			name:  "sbom_attestation_attachments_list",
			query: listSBOMAttestationAttachmentsQuery,
			args: []any{
				sbomAttestationAttachmentFactKind,
				"sha256:rt12920digest",
				"", "", "", "", "", "", "", "",
				10,
				emptyArr, emptyArr, emptyArr,
			},
			wantLeaf: "fact_records_reducer_derived",
		},
		{
			name:  "sbom_attestation_attachments_rollup",
			query: sbomAttestationAttachmentAggregateRollupQuery,
			args: []any{
				"sha256:rt12920digest",
				"", "", "", "", "", "", "",
				emptyArr,
			},
			wantLeaf: "fact_records_reducer_derived",
		},
		{
			name:  "service_catalog_correlations_list",
			query: service.ListServiceCatalogCorrelationsQuery,
			args: []any{
				service.CatalogCorrelationFactKind,
				"", "", "component:default/api",
				"", "", "", "", "", "", "",
				10,
				emptyArr, emptyArr,
			},
			wantLeaf: "fact_records_reducer_derived",
		},
		{
			name:  "service_catalog_correlations_batch",
			query: service.ListServiceCatalogCorrelationsBatchQuery,
			args: []any{
				service.CatalogCorrelationFactKind,
				array.Of([]string{"component:default/api"}),
				emptyArr, emptyArr, emptyArr,
				10,
			},
			wantLeaf: "fact_records_reducer_derived",
		},
		{
			name:  "service_catalog_local_descriptors",
			query: service.ListServiceCatalogLocalDescriptorEvidenceQuery,
			args: []any{
				"git-repository-scope:repository:repo-rt",
				array.Of(facts.ServiceCatalogFactKinds()),
				25,
			},
			wantLeaf: "fact_records_operations",
		},
		{
			name:     "ssm_host_active_facts",
			query:    ssmSQL,
			args:     ssmArgs,
			wantLeaf: "fact_records_cloud_infra",
		},
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	t.Logf("PRUNING_TABLE | %-36s | %-18s | before_leaves | after_leaves | before_hit | after_hit | before_plan_ms | after_plan_ms | before_exec_ms | after_exec_ms | after_leaf",
		"query", "plan_mode")

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeSQL := stripRuntimeDomainFamilyPredicates(tc.query)
			if beforeSQL == tc.query {
				t.Fatalf("%s: stripRuntimeDomainFamilyPredicates changed nothing; query has no domain_family predicate", tc.name)
			}
			assertRuntimeBidirectionalExceptParity(t, ctx, db, tc.name, beforeSQL, tc.query, tc.args)

			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				before := explainRuntimePreparedPlan(t, ctx, conn, fmt.Sprintf("rt_before_%d_%s", idx, mode), mode, beforeSQL, tc.args)
				after := explainRuntimePreparedPlan(t, ctx, conn, fmt.Sprintf("rt_after_%d_%s", idx, mode), mode, tc.query, tc.args)

				t.Logf("PRUNING_TABLE | %-36s | %-18s | %13d | %12d | %10d | %9d | %14.3f | %13.3f | %14.3f | %13.3f | %s",
					tc.name, mode,
					len(before.Leaves), len(after.Leaves),
					before.RootSharedHit, after.RootSharedHit,
					before.PlanningMS, after.PlanningMS,
					before.ExecutionMS, after.ExecutionMS,
					strings.Join(after.Leaves, ","),
				)

				if !slices.Equal(after.Leaves, []string{tc.wantLeaf}) {
					t.Errorf("%s [%s]: AFTER executed leaves = %v, want [%s]", tc.name, mode, after.Leaves, tc.wantLeaf)
				}
				if len(before.Leaves) <= len(after.Leaves) {
					t.Errorf("%s [%s]: BEFORE executed leaves = %d (%v), want strictly more than AFTER %d (%v)",
						tc.name, mode, len(before.Leaves), before.Leaves, len(after.Leaves), after.Leaves)
				}
				if after.RootSharedHit >= before.RootSharedHit {
					t.Errorf("%s [%s]: AFTER root_shared_hit = %d, want strictly less than BEFORE %d",
						tc.name, mode, after.RootSharedHit, before.RootSharedHit)
				}
			}
		})
	}
}
