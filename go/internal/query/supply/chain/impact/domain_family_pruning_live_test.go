// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11944 disposable PostgreSQL 18.7 proof on the full post-524 LIST-partitioned fact_records schema (all 8 fact_records_* leaves seeded) proving exact partition pruning (ActualLoops > 0) under both force_custom_plan and force_generic_plan plus exact bidirectional EXCEPT ALL 0/0 parity across findings_split, aggregates, readiness_target_resolution, readiness_full, grouped_inventory_aws, runtime_context_arms, runtime_environment_evidence, and suppression_split; reads ESHU_POSTGRES_DSN with its disposable opt-in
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

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type impactPruningPlanDoc struct {
	PlanningTime  float64               `json:"Planning Time"`
	ExecutionTime float64               `json:"Execution Time"`
	Plan          impactPruningPlanNode `json:"Plan"`
}

type impactPruningPlanNode struct {
	NodeType     string                  `json:"Node Type"`
	RelationName string                  `json:"Relation Name"`
	Alias        string                  `json:"Alias"`
	IndexName    string                  `json:"Index Name"`
	IndexCond    string                  `json:"Index Cond"`
	Filter       string                  `json:"Filter"`
	ActualLoops  float64                 `json:"Actual Loops"`
	SharedHit    int64                   `json:"Shared Hit Blocks"`
	SharedRead   int64                   `json:"Shared Read Blocks"`
	Plans        []impactPruningPlanNode `json:"Plans"`
}

type impactPruningExplainStats struct {
	Leaves        []string
	LeafDetails   map[string][]string
	RootSharedHit int64
	PlanningMS    float64
	ExecutionMS   float64
}

var stripDomainFamilyPredicatesPattern = regexp.MustCompile(
	`(?i)(?:\bAND\s+(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'|\b(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'\s+AND\b)`,
)

func stripDomainFamilyPredicates(query string) string {
	return stripDomainFamilyPredicatesPattern.ReplaceAllString(query, "")
}

func collectExecutedFactRecordLeaves(node impactPruningPlanNode, seen map[string][]string, skipContainerView bool) {
	if strings.HasPrefix(node.RelationName, "fact_records_") && node.ActualLoops > 0 {
		// Migration 478's container_image_identity_current_supports view holds
		// a legacy arm over fact_records WHERE fact_kind = 'reducer_container_image_identity'
		// (outside package impact; migration 524 preserved its 478 view body).
		if skipContainerView && strings.Contains(node.Filter, "reducer_container_image_identity") {
			return
		}
		seen[node.RelationName] = append(seen[node.RelationName],
			fmt.Sprintf("%s alias=%s idx=%s cond=%q filter=%q loops=%.0f",
				node.NodeType, node.Alias, node.IndexName, node.IndexCond, node.Filter, node.ActualLoops))
	}
	for _, child := range node.Plans {
		collectExecutedFactRecordLeaves(child, seen, skipContainerView)
	}
}

func explainImpactPreparedPlan(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	planMode string,
	query string,
	args []any,
	skipContainerView bool,
) impactPruningExplainStats {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx (%s/%s): %v", stmtName, planMode, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	prepSQL := prepareImpactStatementSQL(t, stmtName, query, args)
	if _, err := tx.ExecContext(ctx, prepSQL); err != nil {
		t.Fatalf("prepare %s (%s): %v", stmtName, planMode, err)
	}
	defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	execSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + executeImpactStatementSQL(t, stmtName, args)
	var raw []byte
	if err := tx.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		t.Fatalf("explain %s (%s): %v", stmtName, planMode, err)
	}
	var docs []impactPruningPlanDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("unmarshal explain JSON (%s/%s): len=%d err=%v", stmtName, planMode, len(docs), err)
	}
	seen := make(map[string][]string)
	collectExecutedFactRecordLeaves(docs[0].Plan, seen, skipContainerView)
	leaves := make([]string, 0, len(seen))
	for leaf := range seen {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	return impactPruningExplainStats{
		Leaves:        leaves,
		LeafDetails:   seen,
		RootSharedHit: docs[0].Plan.SharedHit,
		PlanningMS:    docs[0].PlanningTime,
		ExecutionMS:   docs[0].ExecutionTime,
	}
}

func prepareImpactStatementSQL(t *testing.T, name, statement string, args []any) string {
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
		case time.Time:
			types = append(types, "timestamptz")
		case *array.StringArray:
			types = append(types, "text[]")
		default:
			t.Fatalf("PREPARE %s arg $%d unsupported type %T", name, i+1, arg)
		}
	}
	return "PREPARE " + name + "(" + strings.Join(types, ", ") + ") AS " + stmt
}

func executeImpactStatementSQL(t *testing.T, name string, args []any) string {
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
		case time.Time:
			literals = append(literals, quote(v.UTC().Format(time.RFC3339Nano)))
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

func assertBidirectionalExceptParity(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label string,
	beforeSQL string,
	afterSQL string,
	args []any,
	wantNonEmpty bool,
) {
	t.Helper()
	bTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(beforeSQL), ";"))
	aTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(afterSQL), ";"))
	// Cast row_to_json(t)::text so JSONB/array/NULL columns compare identically
	// under EXCEPT ALL across every query shape.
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
	if wantNonEmpty && afterCount == 0 {
		t.Fatalf("%s returned 0 rows; corpus must exercise non-empty parity", label)
	}
	t.Logf("PARITY | %-32s | rows=%d | EXCEPT=%d/%d", label, afterCount, bMinusA, aMinusB)
}

func seedImpactPruningPartitionedCorpus(t *testing.T, ctx context.Context, database *sql.DB, now time.Time) {
	t.Helper()

	// Seed one active scope+generation per domain family plus dedicated
	// repository/operator/aws/vuln/sbom/scanner/registry scopes.
	scopes := []struct {
		scopeID, scopeKind, sourceSystem, sourceKey, collectorKind, genID string
	}{
		{"git-repository-scope:repository:repo-prune", "repository", "git", "repository:repo-prune", "git", "gen:repo-prune"},
		{supplyChainImpactOperatorSuppressionScopeID, "operator", "operator", supplyChainImpactOperatorSuppressionScopeID, "operator", "gen:op-prune"},
		{"scope:prune:docs", "documentation", "docs", "docs:prune", "docs", "gen:docs-prune"},
		{"scope:prune:aws", "cloud_account", "aws", "aws:111122223333", "aws", "gen:aws-prune"},
		{"scope:prune:iam", "cloud_account", "aws", "aws:iam:prune", "aws_iam", "gen:iam-prune"},
		{"scope:prune:k8s", "cluster", "kubernetes_live", "cluster:prune", "kubernetes_live", "gen:k8s-prune"},
		{"scope:prune:vuln", "vulnerability_intelligence", "vulnerability_intelligence", "vuln:prune", "vulnerability_intelligence", "gen:vuln-prune"},
		{"scope:prune:sbom", "sbom", "sbom", "sbom:prune", "sbom", "gen:sbom-prune"},
		{"scope:prune:pkgreg", "package_registry", "package_registry", "pkgreg:prune", "package_registry", "gen:pkgreg-prune"},
		{"scope:prune:scanner", "scanner_worker", "scanner_worker", "scanner:prune", "scanner_worker", "gen:scanner-prune"},
		{"scope:prune:ops", "operations", "incident", "ops:prune", "incident", "gen:ops-prune"},
		{"scope:prune:reducer", "reducer", "reducer", "reducer:prune", "reducer", "gen:reducer-prune"},
	}
	for _, sc := range scopes {
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $4, $5, $1, $6, $6, 'active', $7, '{}'::jsonb)`,
			sc.scopeID, sc.scopeKind, sc.sourceSystem, sc.sourceKey, sc.collectorKind, now, sc.genID); err != nil {
			t.Fatalf("seed scope %s: %v", sc.scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
			sc.genID, sc.scopeID, now); err != nil {
			t.Fatalf("seed gen %s: %v", sc.genID, err)
		}
	}

	insertFact := func(factID, scopeID, genID, kind, sourceSystem string, payload map[string]any) {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", factID, err)
		}
		postgresproof.SeedFindingFacts(t, database, func() {
			if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', $5, 1, 'observed', $5, $1, $6, $6, FALSE, $7::jsonb)`,
				factID, scopeID, genID, kind, sourceSystem, now, string(body)); err != nil {
				t.Fatalf("insert fact %s (%s): %v", factID, kind, err)
			}
		})
	}

	// Seed 40 noise rows into EVERY ONE of the 8 partitions so every leaf is
	// populated and an unpruned scan cannot elide any leaf as empty.
	noiseKinds := []struct {
		family, kind, scopeID, genID, sourceSystem string
	}{
		{"code", "file", "git-repository-scope:repository:repo-prune", "gen:repo-prune", "git"},
		{"documentation", "documentation_document", "scope:prune:docs", "gen:docs-prune", "docs"},
		{"cloud_infra", "aws_resource", "scope:prune:aws", "gen:aws-prune", "aws"},
		{"identity_secrets", "aws_iam_principal", "scope:prune:iam", "gen:iam-prune", "aws_iam"},
		{"kubernetes_runtime", "ci.run", "scope:prune:k8s", "gen:k8s-prune", "ci"},
		{"supply_chain", "vulnerability.warning", "scope:prune:vuln", "gen:vuln-prune", "vulnerability_intelligence"},
		{"operations", "incident.record", "scope:prune:ops", "gen:ops-prune", "incident"},
		{"reducer_derived", "reducer_cloud_resource_identity", "scope:prune:reducer", "gen:reducer-prune", "reducer"},
	}
	for _, n := range noiseKinds {
		for i := range 40 {
			insertFact(
				fmt.Sprintf("noise:%s:%03d", n.family, i),
				n.scopeID, n.genID, n.kind, n.sourceSystem,
				map[string]any{"noise_index": i, "family": n.family},
			)
		}
	}

	const (
		repoID   = "repository:repo-prune"
		cveID    = "CVE-2026-11944"
		pkgID    = "pkg:npm/lodash"
		digest   = "sha256:prune11944digest"
		account  = "111122223333"
		service  = "service:prune-svc"
		workload = "workload:prune-wl"
		envName  = "prod"
	)

	// 1. code: git dependency variable content_entity + consumption sidecar row
	insertFact("fact:prune:dep:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", "content_entity", "git", map[string]any{
		"repo_id": repoID, "entity_type": "Variable", "entity_name": "lodash",
		"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm"},
	})

	// 2. cloud_infra: ECS aws_image_reference
	insertFact("fact:prune:aws:ref:1", "scope:prune:aws", "gen:aws-prune", "aws_image_reference", "aws", map[string]any{
		"service_kind": "ecs", "account_id": account, "manifest_digest": digest, "image_digest": digest,
	})

	// 3. supply_chain: CVE, affected_package, epss, kev, snapshot, os_package, sbom doc/component, pkg registry, scanner analysis/warning, go_module_evidence
	insertFact("fact:prune:vuln:cve:1", "scope:prune:vuln", "gen:vuln-prune", "vulnerability.cve", "vulnerability_intelligence", map[string]any{
		"cve_id": cveID, "advisory_id": "GHSA-1194-4000-0001", "package_id": pkgID,
	})
	insertFact("fact:prune:vuln:aff:1", "scope:prune:vuln", "gen:vuln-prune", "vulnerability.affected_package", "vulnerability_intelligence", map[string]any{
		"cve_id": cveID, "package_id": pkgID, "purl": pkgID, "ecosystem": "npm", "package_name": "lodash",
	})
	insertFact("fact:prune:vuln:epss:1", "scope:prune:vuln", "gen:vuln-prune", "vulnerability.epss_score", "vulnerability_intelligence", map[string]any{
		"cve_id": cveID, "epss": 0.9,
	})
	insertFact("fact:prune:vuln:kev:1", "scope:prune:vuln", "gen:vuln-prune", "vulnerability.known_exploited", "vulnerability_intelligence", map[string]any{
		"cve_id": cveID, "source": "cisa_kev",
	})
	insertFact("fact:prune:sbom:doc:1", "scope:prune:sbom", "gen:sbom-prune", "sbom.document", "sbom", map[string]any{
		"document_id": "doc:prune:1", "subject_digest": digest,
	})
	insertFact("fact:prune:sbom:comp:1", "scope:prune:sbom", "gen:sbom-prune", "sbom.component", "sbom", map[string]any{
		"document_id": "doc:prune:1", "package_id": pkgID, "purl": pkgID, "ecosystem": "npm", "name": "lodash",
	})
	insertFact("fact:prune:pkgreg:1", "scope:prune:pkgreg", "gen:pkgreg-prune", "package_registry.package", "package_registry", map[string]any{
		"package_id": pkgID, "ecosystem": "npm", "raw_name": "lodash", "normalized_name": "lodash",
	})
	if _, err := database.ExecContext(ctx, `
INSERT INTO package_registry_identity_keys (fact_id, scope_id, generation_id, package_id, ecosystem, package_name)
VALUES ('fact:prune:pkgreg:1', 'scope:prune:pkgreg', 'gen:pkgreg-prune', $1, 'npm', 'lodash')`, pkgID); err != nil {
		t.Fatalf("seed package_registry_identity_keys: %v", err)
	}
	insertFact("fact:prune:scan:analysis:1", "scope:prune:scanner", "gen:scanner-prune", "scanner_worker.analysis", "scanner_worker", map[string]any{
		"image_digest": digest, "image_reference": "registry.example/prune:1",
	})
	insertFact("fact:prune:scan:ospkg:1", "scope:prune:scanner", "gen:scanner-prune", "vulnerability.os_package", "scanner_worker", map[string]any{
		"distro": "alpine", "distro_version": "3.19.1", "name": "openssl",
	})

	// 4. reducer_derived: impact finding + operator suppression + runtime correlations + consumption/attestation
	findingPayload := map[string]any{
		"finding_id":        "finding:prune:1",
		"cve_id":            cveID,
		"advisory_id":       "GHSA-1194-4000-0001",
		"package_id":        pkgID,
		"repository_id":     repoID,
		"subject_digest":    digest,
		"ecosystem":         "npm",
		"impact_status":     "affected_exact",
		"severity_label":    "HIGH",
		"priority_bucket":   "high",
		"priority_score":    85,
		"suppression_state": "active",
		"known_exploited":   true,
	}
	insertFact("fact:prune:finding:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", FindingFactKind, "reducer", findingPayload)
	overridePayload := map[string]any{
		"finding_id":        "finding:prune:override:1",
		"cve_id":            cveID,
		"advisory_id":       "GHSA-1194-4000-0001",
		"package_id":        pkgID,
		"repository_id":     repoID,
		"subject_digest":    digest,
		"suppression_state": "accepted_risk",
		"priority_score":    85,
	}
	insertFact("fact:prune:finding:override:1", supplyChainImpactOperatorSuppressionScopeID, "gen:op-prune", FindingFactKind, "operator", overridePayload)
	insertFact("fact:prune:rt:wl:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", WorkloadIdentityFactKindQuery, "reducer", map[string]any{
		"repository_id": repoID, "workload_id": workload, "entity_keys": []string{workload},
	})
	insertFact("fact:prune:rt:svc:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", serviceCatalogCorrelationFactKind, "reducer", map[string]any{
		"repository_id": repoID, "service_id": service, "workload_id": workload, "outcome": "exact",
	})
	insertFact("fact:prune:rt:cicd:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", cicdRunCorrelationFactKind, "reducer", map[string]any{
		"repository_id": repoID, "environment": envName, "artifact_digest": digest, "environment_evidence": "deploy_event", "outcome": "exact",
	})
	insertFact("fact:prune:rt:pkgcons:1", "git-repository-scope:repository:repo-prune", "gen:repo-prune", "reducer_package_consumption_correlation", "reducer", map[string]any{
		"repository_id": repoID, "package_id": pkgID, "ecosystem": "npm",
	})

	// Seed one canonical winner row so groupedInventoryQuery(GroupedInventoryByEnvironment) returns a bucket.
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
  canonical_key, finding_id, winner_fact_id, winner_scope_id, owner_scope_id,
  cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref,
  impact_status, ecosystem, detection_profile, observed_version, match_reason,
  severity_bucket, priority_bucket, priority_score, suppression_state,
  source_confidence, payload, materialized_at)
VALUES (
  'canon:prune:1', 'finding:prune:1', 'fact:prune:finding:1',
  'git-repository-scope:repository:repo-prune', 'git-repository-scope:repository:repo-prune',
  $4, 'GHSA-1194-4000-0001', $2, $1, $3, 'registry.example/prune:1',
  'affected_exact', 'npm', 'comprehensive', '4.17.20', 'npm_semver_affected_range',
  'high', 'high', 85, 'active', 'observed', '{}'::jsonb, $5)`,
		repoID, pkgID, digest, cveID, now); err != nil {
		t.Fatalf("seed canonical winner: %v", err)
	}

	for _, tbl := range []string{
		"fact_records", "ingestion_scopes", "scope_generations",
		"supply_chain_impact_canonical_winners", "package_registry_identity_keys",
	} {
		if _, err := database.ExecContext(ctx, "ANALYZE "+tbl); err != nil {
			t.Fatalf("ANALYZE %s: %v", tbl, err)
		}
	}
}

func TestImpactDomainFamilyPartitionPruningLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)

	// Confirm the full post-524 LIST-partitioned schema with all 8 leaf partitions.
	var relkind string
	if err := database.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass('fact_records')`).Scan(&relkind); err != nil {
		t.Fatalf("check fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (post-524 LIST partitioned)", relkind)
	}
	var childCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_inherits WHERE inhparent = to_regclass('fact_records')`).Scan(&childCount); err != nil {
		t.Fatalf("count fact_records child partitions: %v", err)
	}
	if childCount != 8 {
		t.Fatalf("fact_records child partitions = %d, want 8", childCount)
	}

	now := time.Date(2026, time.December, 18, 2, 0, 0, 0, time.UTC)
	seedImpactPruningPartitionedCorpus(t, ctx, database, now)

	groupedEnvSQL, err := groupedInventoryQuery(GroupedInventoryByEnvironment)
	if err != nil {
		t.Fatalf("groupedInventoryQuery(environment): %v", err)
	}

	const (
		repoID  = "repository:repo-prune"
		cveID   = "CVE-2026-11944"
		pkgID   = "pkg:npm/lodash"
		digest  = "sha256:prune11944digest"
		account = "111122223333"
		service = "service:prune-svc"
		envName = "prod"
	)

	emptyArr := array.Of([]string(nil))
	listArgs := []any{
		FindingFactKind, cveID, "", "", "", "", "", "",
		service, "", "", "", "", "", 0, "", "", "finding_id", 20, "", true,
		emptyArr, emptyArr, now,
		false, "", "", "", "", emptyArr, "", "",
	}
	listEnvArgs := slices.Clone(listArgs)
	listEnvArgs[8] = ""
	listEnvArgs[10] = account

	aggArgs := []any{
		cveID, "", "", "", "", "", "",
		"", "", "", "", "", "", 0, "", true, "",
		emptyArr, emptyArr, now,
		false, "", "", "", "", emptyArr, "", "",
	}
	groupedEnvArgs := []any{
		cveID, "", "", "", "", "", "",
		"", "", "", "", "", "", 0, "", true, "",
		emptyArr, emptyArr, now, 20, 0,
	}
	explainArgs := []any{
		FindingFactKind, "", "", cveID, pkgID, repoID, "", "", "", "",
		emptyArr, emptyArr, now,
		false, "", "", "", "", emptyArr,
	}
	readinessArgs := readinessQueryArguments(ReadinessQuery{RepositoryID: repoID}, readinessTarget{}, now.Add(-supplyChainImpactReadinessFreshnessWindow))

	type proofCase struct {
		name              string
		sql               string
		args              []any
		allowedLeaves     []string
		wantNonEmpty      bool
		skipContainerView bool
	}
	readinessManifestOnlySQL := "WITH " + strings.TrimSuffix(strings.TrimSpace(readinessPackageManifestActiveCTE), ",") +
		" SELECT fact_id, observed_at FROM package_manifest_active"
	cases := []proofCase{
		{
			name:          "findings_split",
			sql:           ListFindingsQuery,
			args:          listArgs,
			allowedLeaves: []string{"fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "findings_split_aws_env",
			sql:           ListFindingsQuery,
			args:          listEnvArgs,
			allowedLeaves: []string{"fact_records_cloud_infra", "fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "aggregates",
			sql:           AggregateCountQuery,
			args:          aggArgs,
			allowedLeaves: []string{"fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "readiness_target_affected_pkg",
			sql:           readinessAffectedPackageTargetQuery,
			args:          []any{cveID},
			allowedLeaves: []string{"fact_records_supply_chain"},
			wantNonEmpty:  true,
		},
		{
			name:          "readiness_target_digest_sbom",
			sql:           readinessDigestComponentTargetQuery,
			args:          []any{array.Of([]string{digest})},
			allowedLeaves: []string{"fact_records_supply_chain"},
			wantNonEmpty:  true,
		},
		{
			name:          "readiness_target_registry_owner",
			sql:           readinessTargetKeyOwnersQuery,
			args:          []any{array.Of([]string{pkgID}), array.Of([]string{"npm"}), array.Of([]string{"lodash"}), array.Of([]string{pkgID}), array.Of([]string{"npm"}), array.Of([]string{"lodash"})},
			allowedLeaves: []string{"fact_records_supply_chain"},
			wantNonEmpty:  true,
		},
		{
			name:          "readiness_package_manifest_code",
			sql:           strings.ReplaceAll(readinessManifestOnlySQL, "$11", "$1"),
			args:          []any{repoID},
			allowedLeaves: []string{"fact_records_code"},
			wantNonEmpty:  true,
		},
		{
			name:              "readiness_full_repo",
			sql:               ListReadinessQuery,
			args:              readinessArgs,
			allowedLeaves:     []string{"fact_records_code", "fact_records_reducer_derived", "fact_records_supply_chain"},
			wantNonEmpty:      true,
			skipContainerView: true,
		},
		{
			name:          "grouped_inventory_aws",
			sql:           groupedEnvSQL,
			args:          groupedEnvArgs,
			allowedLeaves: []string{"fact_records_cloud_infra", "fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "runtime_context_arms",
			sql:           SelectRuntimeContextQuery,
			args:          []any{array.Of([]string{repoID}), emptyArr, emptyArr, array.Of(supplyChainRuntimeContextClosureScopes([]string{repoID}))},
			allowedLeaves: []string{"fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "runtime_environment_evidence",
			sql:           selectSupplyChainImpactRuntimeEnvironmentEvidenceQuery,
			args:          []any{array.Of([]string{digest}), array.Of([]string{envName}), emptyArr, emptyArr},
			allowedLeaves: []string{"fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
		{
			name:          "suppression_split",
			sql:           ExplainFindingQuery,
			args:          explainArgs,
			allowedLeaves: []string{"fact_records_reducer_derived"},
			wantNonEmpty:  true,
		},
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	t.Logf("PRUNING_TABLE | %-32s | %-18s | before_leaves | after_leaves | before_hit | after_hit | before_plan_ms | after_plan_ms | before_exec_ms | after_exec_ms | after_leaf_names",
		"query", "plan_mode")

	for idx, tc := range cases {
		beforeSQL := stripDomainFamilyPredicates(tc.sql)
		if beforeSQL == tc.sql {
			t.Fatalf("%s: stripDomainFamilyPredicates changed nothing; query has no domain_family predicate", tc.name)
		}

		// 1. Exact bidirectional EXCEPT ALL 0/0 parity.
		assertBidirectionalExceptParity(t, ctx, database, tc.name, beforeSQL, tc.sql, tc.args, tc.wantNonEmpty)

		// 2. EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) under force_custom_plan and force_generic_plan.
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			beforeStats := explainImpactPreparedPlan(t, ctx, conn, fmt.Sprintf("p_before_%d_%s", idx, mode), mode, beforeSQL, tc.args, tc.skipContainerView)
			afterStats := explainImpactPreparedPlan(t, ctx, conn, fmt.Sprintf("p_after_%d_%s", idx, mode), mode, tc.sql, tc.args, tc.skipContainerView)

			t.Logf("PRUNING_TABLE | %-32s | %-18s | %13d | %12d | %10d | %9d | %14.3f | %13.3f | %14.3f | %13.3f | %s",
				tc.name, mode,
				len(beforeStats.Leaves), len(afterStats.Leaves),
				beforeStats.RootSharedHit, afterStats.RootSharedHit,
				beforeStats.PlanningMS, afterStats.PlanningMS,
				beforeStats.ExecutionMS, afterStats.ExecutionMS,
				strings.Join(afterStats.Leaves, ","),
			)

			if len(afterStats.Leaves) == 0 {
				t.Errorf("%s [%s]: expected at least 1 executed fact_records_* leaf, got 0", tc.name, mode)
			}
			for _, leaf := range afterStats.Leaves {
				if !slices.Contains(tc.allowedLeaves, leaf) {
					t.Errorf("%s [%s]: unexpected executed leaf %q (allowed=%v, details=%v)", tc.name, mode, leaf, tc.allowedLeaves, afterStats.LeafDetails[leaf])
				}
			}
			if len(afterStats.Leaves) >= len(beforeStats.Leaves) {
				t.Errorf("%s [%s]: partition pruning did not reduce executed leaves: before=%d (%v) after=%d (%v)",
					tc.name, mode, len(beforeStats.Leaves), beforeStats.Leaves, len(afterStats.Leaves), afterStats.Leaves)
			}
		}
	}
}
