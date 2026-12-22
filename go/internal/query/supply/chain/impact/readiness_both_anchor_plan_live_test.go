// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13146 disposable PostgreSQL 18 proof for the combined image_ref + subject_digest 1,084-package readiness plan (custom + force_generic_plan) and exact snapshot parity; reads ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	bothAnchorTargetDigest = "sha256:1314600000000000000000000000000000000000000000000000000000013146"
	bothAnchorTargetRef    = "registry.example.invalid/platform/app:13146"
)

type bothAnchorPlanNode struct {
	NodeType          string               `json:"Node Type"`
	ParentRelation    string               `json:"Parent Relationship"`
	RelationName      string               `json:"Relation Name"`
	Alias             string               `json:"Alias"`
	IndexName         string               `json:"Index Name"`
	SubplanName       string               `json:"Subplan Name"`
	JoinFilter        string               `json:"Join Filter"`
	ActualTotalTime   float64              `json:"Actual Total Time"`
	ActualLoops       float64              `json:"Actual Loops"`
	ActualRows        float64              `json:"Actual Rows"`
	SharedHitBlocks   float64              `json:"Shared Hit Blocks"`
	SharedReadBlocks  float64              `json:"Shared Read Blocks"`
	TempWrittenBlocks float64              `json:"Temp Written Blocks"`
	Plans             []bothAnchorPlanNode `json:"Plans"`
}

func (n bothAnchorPlanNode) walk(visit func(bothAnchorPlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

type bothAnchorExplainEnvelope struct {
	Plan          bothAnchorPlanNode `json:"Plan"`
	PlanningTime  float64            `json:"Planning Time"`
	ExecutionTime float64            `json:"Execution Time"`
	JIT           *struct {
		Functions float64 `json:"Functions"`
		Timing    struct {
			Total float64 `json:"Total"`
		} `json:"Timing"`
	} `json:"JIT"`
}

func TestSupplyChainImpactReadinessBothAnchorPlanAndParityLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #13146 both-anchor readiness plan proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive administrative DSN: %v", err)
	}
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(
		t, admin, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
		},
	)

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	seedBothAnchor1084Corpus(t, ctx, db, now)

	query := ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, ImageRef: bothAnchorTargetRef}
	guarded := storagepostgres.NewSQLReadStore(db)
	snapGuarded, err := NewPostgresReadinessStoreWithReadStore(guarded).ReadSupplyChainImpactReadiness(ctx, query)
	if err != nil {
		t.Fatalf("ReadSupplyChainImpactReadiness(guarded): %v", err)
	}
	snapPlain, err := NewPostgresReadinessStore(db).ReadSupplyChainImpactReadiness(ctx, query)
	if err != nil {
		t.Fatalf("ReadSupplyChainImpactReadiness(plain): %v", err)
	}
	guardedJSON, err := json.MarshalIndent(snapGuarded, "", "  ")
	if err != nil {
		t.Fatalf("marshal guarded snapshot: %v", err)
	}
	plainJSON, err := json.MarshalIndent(snapPlain, "", "  ")
	if err != nil {
		t.Fatalf("marshal plain snapshot: %v", err)
	}
	if string(guardedJSON) != string(plainJSON) {
		t.Fatalf("guarded vs plain snapshot mismatch:\nguarded=%s\nplain=%s", guardedJSON, plainJSON)
	}

	assertBothAnchorCounts(t, snapGuarded)

	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin target resolution tx: %v", err)
	}
	protected := readinessAuthorityLayoutProtected(ctx, readinessSQLQueryer{database: tx})
	target, err := resolveReadinessTarget(ctx, readinessSQLQueryer{database: tx}, query, protected)
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("resolveReadinessTarget: %v", err)
	}
	if len(target.PackageIDs) != 1084 {
		t.Fatalf("resolved target.PackageIDs = %d, want 1084 (1056 SBOM + 28 Alpine OS)", len(target.PackageIDs))
	}

	freshnessCutoff := now.Add(-supplyChainImpactReadinessFreshnessWindow)
	baseArgs := readinessQueryArguments(query, target, freshnessCutoff)
	currArgs := append(append([]any(nil), baseArgs...), supplyChainImpactCallerAuthorizationArgs(ctx)...)

	dumpDir := strings.TrimSpace(os.Getenv("ESHU_READINESS_13146_DUMP_DIR"))
	if dumpDir != "" {
		if err := os.MkdirAll(dumpDir, 0o755); err != nil {
			t.Fatalf("mkdir dump dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dumpDir, "snapshot.json"), guardedJSON, 0o600); err != nil {
			t.Fatalf("write snapshot dump: %v", err)
		}
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	stmt, stmtArgs := ListReadinessQuery, baseArgs
	if protected {
		stmt, stmtArgs = listCurrentReadinessQuery, currArgs
	}
	if _, err := conn.ExecContext(ctx, readinessPrepareStatement(t, "both_anchor_readiness", stmt, stmtArgs)); err != nil {
		t.Fatalf("PREPARE both_anchor_readiness: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE both_anchor_readiness") }()
	execSQL := repoArmExecuteStatement(t, "both_anchor_readiness", stmtArgs)

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
				t.Fatalf("SET plan_cache_mode = %s: %v", mode, err)
			}
			if _, err := conn.ExecContext(ctx, "SET jit = on"); err != nil {
				t.Fatalf("SET jit = on: %v", err)
			}
			// Warm cache once before recording analyzed plan.
			raw, env := runExplainBothAnchor(t, ctx, conn, execSQL, false)
			raw, env = runExplainBothAnchor(t, ctx, conn, execSQL, false)
			if dumpDir != "" {
				_ = os.WriteFile(filepath.Join(dumpDir, mode+"_jit_on.json"), raw, 0o600)
				rawOff, _ := runExplainBothAnchor(t, ctx, conn, execSQL, true)
				_ = os.WriteFile(filepath.Join(dumpDir, mode+"_jit_off.json"), rawOff, 0o600)
			}

			jitTotal := 0.0
			if env.JIT != nil {
				jitTotal = env.JIT.Timing.Total
			}
			t.Logf("%s (jit=on): planning=%.3fms jit=%.3fms exec=%.3fms hit=%.0f read=%.0f temp_written=%.0f",
				mode, env.PlanningTime, jitTotal, env.ExecutionTime,
				env.Plan.SharedHitBlocks, env.Plan.SharedReadBlocks, env.Plan.TempWrittenBlocks)

			assertBothAnchorBoundedPlan(t, mode, env.Plan)
		})
	}
}

func assertBothAnchorCounts(t *testing.T, snap packet.ReadinessSnapshot) {
	t.Helper()
	counts := evidenceFamilyCounts(snap)
	for family, want := range map[string]int{
		packet.EvidenceFamilySBOMComponent:          1056,
		packet.EvidenceFamilyVulnerabilityOSPackage: 28,
		packet.EvidenceFamilyScannerWorkerAnalysis:  1,
		packet.EvidenceFamilySBOMAttestation:        2,
		packet.EvidenceFamilyContainerImageIdentity: 1,
		packet.EvidenceFamilyVulnerabilityAdvisory:  14,
	} {
		if got := counts[family]; got != want {
			t.Fatalf("%s = %d, want %d", family, got, want)
		}
	}
	if len(snap.SourceStates) != 8 {
		t.Fatalf("derived source_states count = %d, want 8: %#v", len(snap.SourceStates), snap.SourceStates)
	}
}

func runExplainBothAnchor(
	t *testing.T, ctx context.Context, conn *sql.Conn, execSQL string, txJITOff bool,
) ([]byte, bothAnchorExplainEnvelope) {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if txJITOff {
		if err := setJITOff(ctx, legacyAggregateQueryer{database: tx}); err != nil {
			t.Fatalf("setJITOff in explain tx: %v", err)
		}
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execSQL).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN both-anchor readiness: %v", err)
	}
	var plans []bothAnchorExplainEnvelope
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON: err=%v len=%d", err, len(plans))
	}
	return raw, plans[0]
}

func assertBothAnchorBoundedPlan(t *testing.T, mode string, root bothAnchorPlanNode) {
	t.Helper()
	var usedAttestationIdx, usedSBOMCompIdx bool
	root.walk(func(n bothAnchorPlanNode) {
		if n.TempWrittenBlocks > 0 {
			t.Errorf("%s: temp spill on %s (subplan=%q temp_written=%.0f)", mode, n.NodeType, n.SubplanName, n.TempWrittenBlocks)
		}
		if strings.Contains(n.JoinFilter, "= ANY (") && strings.Contains(n.JoinFilter, "package_name") {
			t.Errorf("%s: quadratic Join Filter on planner_skipped_packages: %s", mode, n.JoinFilter)
		}
		if strings.Contains(n.IndexName, "fact_records_sbom_attestation_attachments_subject_idx") && n.ActualLoops > 0 {
			usedAttestationIdx = true
		}
		if strings.Contains(n.IndexName, "fact_records_sbom_component_document_id_idx") && n.ActualLoops > 0 {
			usedSBOMCompIdx = true
		}
		if n.SubplanName == "CTE os_package_active" && n.ActualRows > 100 {
			t.Errorf("%s: CTE os_package_active scanned %.0f rows across unrelated scopes", mode, n.ActualRows)
		}
	})

	var appendBranches []bothAnchorPlanNode
	for _, child := range root.Plans {
		if child.ParentRelation != "InitPlan" {
			appendBranches = append(appendBranches, child)
		}
	}
	if root.NodeType == "Append" && len(appendBranches) >= 15 {
		appendBranches[14].walk(func(n bothAnchorPlanNode) {
			if n.RelationName == "ingestion_scopes" && n.ActualRows > 100 {
				t.Errorf("%s: vulnerability_os_package scanned %.0f ingestion_scopes rows", mode, n.ActualRows)
			}
			if n.NodeType == "Subquery Scan" && n.Alias == "os_package" && n.ActualRows > 100 {
				t.Errorf("%s: vulnerability_os_package scanned %.0f os_package rows", mode, n.ActualRows)
			}
		})
	}
	if !usedAttestationIdx {
		t.Errorf("%s: sbom_attestation did not use fact_records_sbom_attestation_attachments_subject_idx", mode)
	}
	if !usedSBOMCompIdx {
		t.Errorf("%s: sbom_component did not use fact_records_sbom_component_document_id_idx", mode)
	}
}

func seedBothAnchor1084Corpus(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	exec := func(label, q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	exec("backfill marker", `INSERT INTO package_manifest_consumption_key_backfill_markers (marker_name, completed_at) VALUES ($1, $2)`,
		storagepostgres.PackageManifestConsumptionKeyBackfillMarker, now)

	// 4,400 noise scopes + 3 target scopes = 4,403 active scopes.
	exec("scopes", `
WITH defs AS (
    SELECT 'noise-vi-' || i AS sid, 'package' AS sk, 'vulnerability_intelligence' AS ck FROM generate_series(1, 2500) AS i
    UNION ALL SELECT 'noise-git-' || i, 'repository', 'git' FROM generate_series(1, 1200) AS i
    UNION ALL SELECT 'noise-pr-' || i, 'package', 'package_registry' FROM generate_series(1, 400) AS i
    UNION ALL SELECT 'noise-sbom-' || i, 'sbom', 'sbom_document' FROM generate_series(1, 250) AS i
    UNION ALL SELECT 'noise-scan-' || i, 'container_image', 'scanner_worker' FROM generate_series(1, 50) AS i
    UNION ALL SELECT * FROM (VALUES
        ('target-sbom-13146', 'sbom', 'sbom_document'),
        ('target-scan-13146', 'container_image', 'scanner_worker'),
        ('target-vi-13146', 'package', 'vulnerability_intelligence')
    ) AS t(sid, sk, ck)
)
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT sid, sk, ck, sid, ck, sid, $1::timestamptz, $1::timestamptz, 'active', '{}'::jsonb FROM defs`, now)
	exec("generations", `
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT scope_id, 'gen:' || scope_id, 'sync', $1::timestamptz, $1::timestamptz, 'active', $1::timestamptz
FROM ingestion_scopes WHERE scope_id LIKE 'noise-%' OR scope_id LIKE 'target-%'`, now)
	exec("activate scopes", `UPDATE ingestion_scopes SET active_generation_id = 'gen:' || scope_id WHERE scope_id LIKE 'noise-%' OR scope_id LIKE 'target-%'`)

	// Noise scanner_worker analysis + 1,500 noise vulnerability.os_package rows.
	exec("noise scanner analysis", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-scan-analysis-' || i, 'noise-scan-' || i, 'gen:noise-scan-' || i, 'scanner_worker.analysis', 'noise-scan-analysis-k-' || i, 'scanner_worker', 'noise-scan-analysis-' || i,
    $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('analyzer', 'ospkg', 'target_kind', 'image', 'target_locator_hash', md5('noise-scan-' || i),
        'analysis_status', 'completed', 'coverage_status', 'supported', 'result_count', 30, 'fact_count', 30,
        'image_reference', 'registry.example.invalid/noise/img:' || i, 'image_digest', 'sha256:' || repeat(lpad(to_hex(i), 8, '0'), 8),
        'evidence_source', 'scanner_worker', 'extraction_reason', 'scheduled_scan'),
    fact_domain_family('scanner_worker.analysis')
FROM generate_series(1, 50) AS i`, now)
	exec("noise os_package", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-ospkg-' || i || '-' || p, 'noise-scan-' || i, 'gen:noise-scan-' || i, 'vulnerability.os_package', 'noise-ospkg-k-' || i || '-' || p, 'scanner_worker', 'noise-ospkg-' || i || '-' || p,
    $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('distro', 'alpine', 'distro_version', '3.18.4', 'package_manager', 'apk', 'name', 'noise-alp-' || p, 'arch', 'x86_64',
        'installed_version_raw', '1.0.0-r0', 'repository_class', 'vendor', 'vendor_advisory_source', 'alpine', 'purl', 'pkg:apk/alpine/noise-alp-' || p || '@1.0.0-r0'),
    fact_domain_family('vulnerability.os_package')
FROM generate_series(1, 50) AS i, generate_series(1, 30) AS p`, now)

	// Noise SBOM docs/components/attestations across 10 shared SBOM scopes
	// (25 docs per scope, including target-sbom-13146) so document_id is more
	// selective than (scope_id, generation_id), matching production SBOM scopes.
	exec("noise sbom docs", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-sbom-doc-' || i,
    CASE WHEN i <= 25 THEN 'target-sbom-13146' ELSE 'noise-sbom-' || (((i - 26) % 9) + 1) END,
    CASE WHEN i <= 25 THEN 'gen:target-sbom-13146' ELSE 'gen:noise-sbom-' || (((i - 26) % 9) + 1) END,
    'sbom.document', 'noise-sbom-doc-k-' || i, 'sbom_document', 'noise-sbom-doc-' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('document_id', 'noise-doc-' || i, 'subject_digest', 'sha256:' || repeat(lpad(to_hex(1000 + i), 8, '0'), 8)),
    fact_domain_family('sbom.document')
FROM generate_series(1, 250) AS i`, now)
	exec("noise sbom components", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-sbom-comp-' || i || '-' || c,
    CASE WHEN i <= 25 THEN 'target-sbom-13146' ELSE 'noise-sbom-' || (((i - 26) % 9) + 1) END,
    CASE WHEN i <= 25 THEN 'gen:target-sbom-13146' ELSE 'gen:noise-sbom-' || (((i - 26) % 9) + 1) END,
    'sbom.component', 'noise-sbom-comp-k-' || i || '-' || c, 'sbom_document', 'noise-sbom-comp-' || i || '-' || c, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('document_id', 'noise-doc-' || i, 'name', 'noise-lib-' || c, 'purl', 'pkg:npm/noise-lib-' || c || '@1.0.0'),
    fact_domain_family('sbom.component')
FROM generate_series(1, 250) AS i, generate_series(1, 40) AS c`, now)
	exec("noise sbom attestations", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-attest-' || i, 'noise-sbom-' || i, 'gen:noise-sbom-' || i, 'reducer_sbom_attestation_attachment', 'noise-attest-k-' || i, 'reducer', 'noise-attest-' || i,
    $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('subject_digest', 'sha256:' || repeat(lpad(to_hex(1000 + i), 8, '0'), 8), 'attachment_status', 'attached', 'document_id', 'noise-doc-' || i),
    fact_domain_family('reducer_sbom_attestation_attachment')
FROM generate_series(1, 250) AS i`, now)

	// Target image identity, SBOM document, and 2 SBOM attestations.
	exec("target image facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('target-id-13146', 'target-sbom-13146', 'gen:target-sbom-13146', 'reducer_container_image_identity', 'target-id-k', 'reducer', 'target-id-13146', $1::timestamptz, $1::timestamptz, FALSE,
   jsonb_build_object('digest', $2::text, 'image_ref', $3::text), fact_domain_family('reducer_container_image_identity')),
  ('target-doc-13146', 'target-sbom-13146', 'gen:target-sbom-13146', 'sbom.document', 'target-doc-k', 'sbom_document', 'target-doc-13146', $1::timestamptz, $1::timestamptz, FALSE,
   jsonb_build_object('document_id', 'doc-13146', 'subject_digest', $2::text), fact_domain_family('sbom.document')),
  ('target-att-1', 'target-sbom-13146', 'gen:target-sbom-13146', 'reducer_sbom_attestation_attachment', 'target-att-k-1', 'reducer', 'target-att-1', $1::timestamptz, $1::timestamptz, FALSE,
   jsonb_build_object('subject_digest', $2::text, 'attachment_status', 'attached', 'document_id', 'doc-13146'), fact_domain_family('reducer_sbom_attestation_attachment')),
  ('target-att-2', 'target-sbom-13146', 'gen:target-sbom-13146', 'reducer_sbom_attestation_attachment', 'target-att-k-2', 'reducer', 'target-att-2', $1::timestamptz, $1::timestamptz, FALSE,
   jsonb_build_object('subject_digest', $2::text, 'attachment_status', 'verified', 'document_id', 'doc-13146'), fact_domain_family('reducer_sbom_attestation_attachment'))`,
		now, bothAnchorTargetDigest, bothAnchorTargetRef)

	// 1,056 SBOM components across 7 ecosystems (151 x 6 + 150 = 1,056).
	type ecoSpec struct {
		name                                string
		count                               int
		purlTmpl, pkgTmpl, stateEco, keyEco string
	}
	ecosystems := []ecoSpec{
		{"npm", 151, "pkg:npm/app-npm-%s@1.0.0", "app-npm-%s", "npm", "npm"},
		{"pypi", 151, "pkg:pypi/app-pypi-%s@1.0.0", "app-pypi-%s", "pypi", "pypi"},
		{"go", 151, "pkg:golang/example.com/app-go-%s@1.0.0", "example.com/app-go-%s", "go", "gomod"},
		{"maven", 151, "pkg:maven/org.example/app-maven-%s@1.0.0", "org.example:app-maven-%s", "maven", "maven"},
		{"nuget", 151, "pkg:nuget/app-nuget-%s@1.0.0", "app-nuget-%s", "nuget", "nuget"},
		{"cargo", 151, "pkg:cargo/app-cargo-%s@1.0.0", "app-cargo-%s", "cargo", "cargo"},
		{"composer", 150, "pkg:composer/vendor/app-composer-%s@1.0.0", "vendor/app-composer-%s", "composer", "composer"},
	}
	for _, eco := range ecosystems {
		exec("sbom components "+eco.name, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'sbom-comp-' || $2::text || '-' || i, 'target-sbom-13146', 'gen:target-sbom-13146', 'sbom.component', 'sbom-comp-k-' || $2::text || '-' || i, 'sbom_document', 'sbom-comp-' || $2::text || '-' || i,
    $1::timestamptz, $1::timestamptz, FALSE, jsonb_build_object('document_id', 'doc-13146', 'name', format($3::text, i), 'purl', format($4::text, i)), fact_domain_family('sbom.component')
FROM generate_series(1, $5::int) AS i`, now, eco.name, eco.pkgTmpl, eco.purlTmpl, eco.count)
	}

	// Target scanner_worker.analysis + 28 Alpine vulnerability.os_package rows.
	exec("target scanner analysis", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ('target-scan-analysis', 'target-scan-13146', 'gen:target-scan-13146', 'scanner_worker.analysis', 'target-scan-analysis-k', 'scanner_worker', 'target-scan-analysis', $1::timestamptz, $1::timestamptz, FALSE,
  jsonb_build_object('analyzer', 'ospkg', 'target_kind', 'image', 'target_locator_hash', md5('target-scan-13146'),
      'analysis_status', 'completed', 'coverage_status', 'supported', 'result_count', 28, 'fact_count', 28,
      'image_reference', $3::text, 'image_digest', $2::text, 'evidence_source', 'scanner_worker', 'extraction_reason', 'scheduled_scan'),
  fact_domain_family('scanner_worker.analysis'))`, now, bothAnchorTargetDigest, bothAnchorTargetRef)
	exec("target 28 alpine os_packages", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'target-ospkg-' || p, 'target-scan-13146', 'gen:target-scan-13146', 'vulnerability.os_package', 'target-ospkg-k-' || p, 'scanner_worker', 'target-ospkg-' || p,
    $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('distro', 'alpine', 'distro_version', '3.18.4', 'package_manager', 'apk', 'name', 'alp-target-' || p, 'arch', 'x86_64',
        'installed_version_raw', '1.0.0-r0', 'repository_class', 'vendor', 'vendor_advisory_source', 'alpine', 'purl', 'pkg:apk/alpine/alp-target-' || p || '@1.0.0-r0'),
    fact_domain_family('vulnerability.os_package')
FROM generate_series(1, 28) AS p`, now)

	// Advisories (14 matching + 2,000 noise).
	exec("advisories", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'target-adv-npm-' || i, 'target-vi-13146', 'gen:target-vi-13146', 'vulnerability.affected_package', 'target-adv-npm-k-' || i, 'vulnerability_intelligence', 'target-adv-npm-' || i,
    $1::timestamptz, $1::timestamptz, FALSE, jsonb_build_object('cve_id', 'CVE-2026-900' || i, 'package_id', 'npm://registry.npmjs.org/app-npm-' || i, 'ecosystem', 'npm', 'package_name', 'app-npm-' || i), fact_domain_family('vulnerability.affected_package')
FROM generate_series(1, 7) AS i
UNION ALL
SELECT 'target-adv-alp-' || i, 'target-vi-13146', 'gen:target-vi-13146', 'vulnerability.affected_package', 'target-adv-alp-k-' || i, 'vulnerability_intelligence', 'target-adv-alp-' || i,
    $1::timestamptz, $1::timestamptz, FALSE, jsonb_build_object('cve_id', 'CVE-2026-910' || i, 'package_id', 'os://alpine/alp-target-' || i, 'ecosystem', 'os', 'package_name', 'alp-target-' || i), fact_domain_family('vulnerability.affected_package')
FROM generate_series(1, 7) AS i
UNION ALL
SELECT 'noise-adv-' || i, 'noise-vi-' || ((i % 20) + 1), 'gen:noise-vi-' || ((i % 20) + 1), 'vulnerability.affected_package', 'noise-adv-k-' || i, 'vulnerability_intelligence', 'noise-adv-' || i,
    $1::timestamptz, $1::timestamptz, FALSE, jsonb_build_object('cve_id', 'CVE-2025-' || lpad(i::text, 5, '0'), 'package_id', 'npm://registry.npmjs.org/unrelated-' || i, 'ecosystem', 'npm', 'package_name', 'unrelated-' || i), fact_domain_family('vulnerability.affected_package')
FROM generate_series(1, 2000) AS i`, now)

	// Vulnerability intelligence instance (v1 component_config) + derived OSV states + planner run.
	exec("vuln intel instance", `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, claims_enabled, configuration, last_observed_at, created_at, updated_at)
VALUES ('vi-13146', 'vulnerability_intelligence', 'continuous', TRUE, TRUE, $1::jsonb, $2, $2, $2)`,
		`{"schema_version":"eshu.component.instance.v1","component_id":"dev.eshu.collector.vulnerability_intelligence","component_config":{"targets":[],"derive_from_owned_packages":{"enabled":true,"sources":["osv"],"ecosystems":["npm","pypi","go","maven","nuget","cargo","composer"]},"derive_from_installed_evidence":{"enabled":true,"sources":["osv"],"ecosystems":["alpine"]}}}`, now)
	for _, eco := range ecosystems {
		covered := eco.count
		if eco.name == "npm" {
			covered = eco.count - 20
		}
		exec("derived states "+eco.name, `
WITH scopes AS (SELECT format('vuln-intel://osv/%s/' || $3::text || '?version=1.0.0', $2::text, i) AS sid, format($3::text, i) AS pname FROM generate_series(1, $4::int) AS i),
st AS (INSERT INTO vulnerability_source_states (collector_instance_id, scope_id, source, ecosystem, freshness_state, terminal_status, last_attempt_at, last_success_at, updated_at)
    SELECT 'vi-13146', sid, 'osv', $2::text, 'fresh', 'succeeded', $1::timestamptz, $1::timestamptz, $1::timestamptz FROM scopes)
INSERT INTO vulnerability_source_state_packages (collector_instance_id, scope_id, ecosystem, package_name)
SELECT 'vi-13146', sid, $5::text, lower(pname) FROM scopes`, now, eco.stateEco, eco.pkgTmpl, covered, eco.keyEco)
	}
	exec("derived alpine states", `
WITH scopes AS (
    SELECT 'vuln-intel://osv/alpine/alp-target-' || p || '?release=v3.18&version=1.0.0-r0' AS sid, 'alp-target-' || p AS pname, 'fresh' AS fs, 'succeeded' AS ts, $1::timestamptz AS at FROM generate_series(1, 24) AS p
    UNION ALL
    SELECT 'vuln-intel://osv/alpine/alp-target-' || p || '?release=v3.17&version=0.9.0-r0', 'alp-target-' || p, 'failed', 'failed_retryable', $1::timestamptz - interval '1 hour' FROM generate_series(1, 4) AS p
), st AS (
    INSERT INTO vulnerability_source_states (collector_instance_id, scope_id, source, ecosystem, freshness_state, terminal_status, last_attempt_at, last_success_at, updated_at)
    SELECT 'vi-13146', sid, 'osv', 'alpine', fs, ts, at, CASE WHEN fs = 'fresh' THEN at ELSE NULL END, at FROM scopes
)
INSERT INTO vulnerability_source_state_packages (collector_instance_id, scope_id, ecosystem, package_name)
SELECT 'vi-13146', sid, 'os', pname FROM scopes`, now)
	exec("latest planner run", `
WITH planned_targets AS (
    SELECT jsonb_build_object('source', 'osv', 'ecosystem', 'alpine', 'derived', TRUE, 'target_class', 'installed_os_package',
        'scope_id', 'vuln-intel://osv/alpine/batch-' || b || '-' || repeat('x', 1400) || '?release=v3.18&version=1.0.0-r0',
        'queries', (SELECT jsonb_agg(jsonb_build_object('package_name', CASE WHEN b = 1 AND q <= 28 THEN 'alp-target-' || q ELSE 'planned-alp-' || b || '-' || q END)) FROM generate_series(1, 40) AS q)
    ) AS target FROM generate_series(1, 400) AS b
), skipped_pkgs AS (
    SELECT jsonb_build_object('ecosystem', 'npm', 'package_name', 'app-npm-' || i) AS pkg FROM generate_series(132, 151) AS i
    UNION ALL
    SELECT jsonb_build_object('ecosystem', 'npm', 'package_name', 'skipped-noise-' || i) FROM generate_series(1, 580) AS i
)
INSERT INTO workflow_runs (run_id, trigger_kind, status, requested_scope_set, requested_collector, created_at, updated_at)
VALUES ('vi-13146:schedule:latest', 'schedule', 'collection_complete',
    jsonb_build_object('collector_instance_id', 'vi-13146', 'targets', (SELECT jsonb_agg(target) FROM planned_targets),
        'skipped_targets', jsonb_build_array(jsonb_build_object('collector_kind', 'vulnerability_intelligence', 'target_class', 'owned_package',
            'reason', 'derived_target_non_exact_version', 'packages', (SELECT jsonb_agg(pkg) FROM skipped_pkgs)))),
    'vulnerability_intelligence', $1::timestamptz, $1::timestamptz)`, now)

	exec("analyze", `ANALYZE`)
}
