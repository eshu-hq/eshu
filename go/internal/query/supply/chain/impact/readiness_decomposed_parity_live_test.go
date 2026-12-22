// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13165 disposable PostgreSQL 18 differential parity (decomposed vs monolithic) and EXPLAIN (ANALYZE, BUFFERS) before/after planning and execution proof across all readiness anchor shapes, auth modes, unsupported target kinds, govulncheck, stale/fresh states, malformed config, and >200 overflow; reads ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	parity13165RepoID   = "repository:parity-13165"
	parity13165PkgID    = "npm://registry.npmjs.org/app-npm-1"
	parity13165CVE      = "CVE-2026-9001"
	parity13165Advisory = "GHSA-13165-0001"
)

func TestSupplyChainImpactReadinessDecomposedParityAndPlanLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #13165 decomposed readiness parity and plan proof")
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
	seedDecomposedParityExtensions(t, ctx, db, now)

	scopedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "tenant-13165", WorkspaceID: "ws-13165",
		SubjectClass: "collector", PolicyRevisionHash: "policy-13165",
		AllowedScopeIDs: []string{"target-scan-13146", "parity-scan-13165"},
	})

	cases := []struct {
		name  string
		ctx   context.Context
		query ReadinessQuery
	}{
		{"CVE-only", ctx, ReadinessQuery{CVEID: parity13165CVE}},
		{"Package-only", ctx, ReadinessQuery{PackageID: parity13165PkgID}},
		{"Repository-only", ctx, ReadinessQuery{RepositoryID: parity13165RepoID}},
		{"SubjectDigest-only", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest}},
		{"ImageRef-only", ctx, ReadinessQuery{ImageRef: bothAnchorTargetRef}},
		{"SubjectDigest+ImageRef", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, ImageRef: bothAnchorTargetRef}},
		{"SubjectDigest+Repository", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, RepositoryID: parity13165RepoID}},
		{"Package+Repository", ctx, ReadinessQuery{PackageID: parity13165PkgID, RepositoryID: parity13165RepoID}},
		{"CVE+Package", ctx, ReadinessQuery{CVEID: parity13165CVE, PackageID: parity13165PkgID}},
		{"CVE+AdvisoryID", ctx, ReadinessQuery{CVEID: parity13165CVE, AdvisoryID: parity13165Advisory}},
		{"SubjectDigest+AdvisoryID", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, AdvisoryID: parity13165Advisory}},
		{"Whitespace-RepositoryID", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, RepositoryID: " "}},
		{"Whitespace-SubjectDigest", ctx, ReadinessQuery{CVEID: parity13165CVE, SubjectDigest: " "}},
		{"Whitespace-ImageRef", ctx, ReadinessQuery{CVEID: parity13165CVE, ImageRef: " "}},
		{"Whitespace-PackageID", ctx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, PackageID: " "}},
		{"Scoped-SubjectDigest+ImageRef", scopedCtx, ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, ImageRef: bothAnchorTargetRef}},
		{"Scoped-Repository-only", scopedCtx, ReadinessQuery{RepositoryID: parity13165RepoID}},
	}

	store := NewPostgresReadinessStore(db)
	for _, protected := range []bool{true, false} {
		variant := "legacy"
		if protected {
			variant = "protected"
		}
		t.Run("parity/"+variant, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					snapDecomposed, snapMonolithic := runDecomposedVsMonolithicInSingleSnapshot(
						t, tc.ctx, db, store, tc.query, protected,
					)
					gotJSON := mustMarshalJSON(t, snapDecomposed)
					wantJSON := mustMarshalJSON(t, snapMonolithic)
					if gotJSON != wantJSON {
						t.Fatalf("ReadinessSnapshot mismatch:\ndecomposed=%s\nmonolithic=%s", gotJSON, wantJSON)
					}
					if tc.name == "SubjectDigest+Repository" && protected {
						assertAllSixUnsupportedTargetKinds(t, snapDecomposed)
						assertHasSource(t, snapDecomposed.SourceStates, "govulncheck")
					}
					if tc.name == "Repository-only" && protected {
						assertHasSource(t, snapDecomposed.SourceStates, "govulncheck")
					}
				})
			}
		})
	}

	t.Run("explain_before_vs_after", func(t *testing.T) {
		benchmarkShapes := []struct {
			name  string
			query ReadinessQuery
		}{
			{"SubjectDigest+ImageRef", ReadinessQuery{SubjectDigest: bothAnchorTargetDigest, ImageRef: bothAnchorTargetRef}},
			{"SubjectDigest-only", ReadinessQuery{SubjectDigest: bothAnchorTargetDigest}},
			{"Repository-only", ReadinessQuery{RepositoryID: parity13165RepoID}},
			{"CVE-only", ReadinessQuery{CVEID: parity13165CVE}},
			{"Package-only", ReadinessQuery{PackageID: parity13165PkgID}},
		}
		for _, shape := range benchmarkShapes {
			t.Run(shape.name, func(t *testing.T) {
				compareDecomposedVsMonolithicExplain(t, ctx, db, shape.name, shape.query, now)
			})
		}
	})

	t.Run("fail_closed_overflow_and_malformed_parity", func(t *testing.T) {
		assertFailClosedParity(t, ctx, db, store, now)
	})
}

func runDecomposedVsMonolithicInSingleSnapshot(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	store PostgresReadinessStore,
	query ReadinessQuery,
	protected bool,
) (packet.ReadinessSnapshot, packet.ReadinessSnapshot) {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := setJITOff(ctx, legacyAggregateQueryer{database: tx}); err != nil {
		t.Fatalf("setJITOff: %v", err)
	}
	q := readinessSQLQueryer{database: tx}
	var target readinessTarget
	if query.needsTargetResolution() {
		target, err = resolveReadinessTarget(ctx, q, query, protected)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(%+v): %v", query, err)
		}
	}
	decomposed, err := store.readSupplyChainImpactReadiness(ctx, q, query, target, protected, true)
	if err != nil {
		t.Fatalf("decomposed readiness(%+v): %v", query, err)
	}
	monolithic, err := store.readSupplyChainImpactReadiness(ctx, q, query, target, protected, false)
	if err != nil {
		t.Fatalf("monolithic readiness(%+v): %v", query, err)
	}
	return decomposed, monolithic
}

func compareDecomposedVsMonolithicExplain(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label string,
	query ReadinessQuery,
	now time.Time,
) {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin target tx: %v", err)
	}
	q := readinessSQLQueryer{database: tx}
	protected := readinessAuthorityLayoutProtected(ctx, q)
	var target readinessTarget
	if query.needsTargetResolution() {
		target, err = resolveReadinessTarget(ctx, q, query, protected)
	}
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("resolve target: %v", err)
	}

	freshnessCutoff := now.Add(-supplyChainImpactReadinessFreshnessWindow)
	canonicalArgs := readinessQueryArguments(query, target, freshnessCutoff)
	if protected {
		canonicalArgs = append(canonicalArgs, supplyChainImpactCallerAuthorizationArgs(ctx)...)
	}
	monoSQL := ListReadinessQuery
	if protected {
		monoSQL = listCurrentReadinessQuery
	}
	groups := selectReadinessGroupQueries(query, protected)

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, readinessPrepareStatement(t, "mono_13165", monoSQL, canonicalArgs)); err != nil {
		t.Fatalf("PREPARE mono_13165: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE mono_13165") }()
	monoExec := repoArmExecuteStatement(t, "mono_13165", canonicalArgs)

	groupExecs := make([]string, len(groups))
	preparedNames := make([]string, 0, len(groups))
	defer func() {
		for _, name := range preparedNames {
			_, _ = conn.ExecContext(ctx, "DEALLOCATE "+name)
		}
	}()
	for i, group := range groups {
		stmtName := fmt.Sprintf("grp_13165_%d", i)
		bound := group.bind(canonicalArgs)
		if _, err := conn.ExecContext(ctx, readinessPrepareStatement(t, stmtName, group.sql, bound)); err != nil {
			t.Fatalf("PREPARE %s (%s): %v", stmtName, group.name, err)
		}
		preparedNames = append(preparedNames, stmtName)
		groupExecs[i] = repoArmExecuteStatement(t, stmtName, bound)
	}

	applyJCL := protected && (query.hasRawImageAnchor() || query.RepositoryID != "")
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
			t.Fatalf("SET plan_cache_mode=%s: %v", mode, err)
		}
		_, _ = runExplainBothAnchor(t, ctx, conn, monoExec, true)
		_, monoEnv := runExplainBothAnchor(t, ctx, conn, monoExec, true)

		var decPlan, decExec, decHit, decRead, decTemp float64
		for i, execSQL := range groupExecs {
			_, _ = runExplainWithReadinessSettings(t, ctx, conn, execSQL, applyJCL)
			_, env := runExplainWithReadinessSettings(t, ctx, conn, execSQL, applyJCL)
			decPlan += env.PlanningTime
			decExec += env.ExecutionTime
			decHit += env.Plan.SharedHitBlocks
			decRead += env.Plan.SharedReadBlocks
			decTemp += env.Plan.TempWrittenBlocks
			if env.Plan.TempWrittenBlocks > 0 {
				t.Errorf("%s %s group %s spilled %.0f temp blocks", label, mode, groups[i].name, env.Plan.TempWrittenBlocks)
			}
		}
		t.Logf("%s [%s] monolithic: plan=%.2fms exec=%.2fms hit=%.0f read=%.0f temp=%.0f | decomposed(%d groups, jcl5=%t): plan=%.2fms exec=%.2fms hit=%.0f read=%.0f temp=%.0f",
			label, mode,
			monoEnv.PlanningTime, monoEnv.ExecutionTime, monoEnv.Plan.SharedHitBlocks, monoEnv.Plan.SharedReadBlocks, monoEnv.Plan.TempWrittenBlocks,
			len(groups), applyJCL, decPlan, decExec, decHit, decRead, decTemp)
		if mode == "force_custom_plan" && decPlan >= monoEnv.PlanningTime {
			t.Errorf("%s force_custom_plan decomposed planning (%.2fms) did not beat monolithic (%.2fms)", label, decPlan, monoEnv.PlanningTime)
		}
	}
}

func runExplainWithReadinessSettings(t *testing.T, ctx context.Context, conn *sql.Conn, execSQL string, applyJCL bool) ([]byte, bothAnchorExplainEnvelope) {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := legacyAggregateQueryer{database: tx}
	if err := setJITOff(ctx, q); err != nil {
		t.Fatalf("setJITOff: %v", err)
	}
	if applyJCL {
		if err := setReadinessJoinCollapseLimit(ctx, q); err != nil {
			t.Fatalf("setReadinessJoinCollapseLimit: %v", err)
		}
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execSQL).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN decomposed readiness: %v", err)
	}
	var plans []bothAnchorExplainEnvelope
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON: err=%v len=%d", err, len(plans))
	}
	return raw, plans[0]
}

func assertFailClosedParity(t *testing.T, ctx context.Context, db *sql.DB, store PostgresReadinessStore, now time.Time) {
	t.Helper()
	// 1. Seed >200 configured NVD targets for parity13165CVE -> overflow.
	if _, err := db.ExecContext(ctx, `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, claims_enabled, configuration, last_observed_at, created_at, updated_at)
VALUES ('vi-overflow-13165', 'vulnerability_intelligence', 'continuous', TRUE, TRUE,
  jsonb_build_object('targets', (SELECT jsonb_agg(jsonb_build_object('scope_id', 'vuln-intel://nvd/ovf-' || i, 'source', 'nvd', 'cve_ids', jsonb_build_array($1::text))) FROM generate_series(1, 205) AS i)),
  $2, $2, $2)`, parity13165CVE, now); err != nil {
		t.Fatalf("seed overflow instance: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM collector_instances WHERE instance_id IN ('vi-overflow-13165', 'vi-malformed-13165')`)
	})

	query := ReadinessQuery{CVEID: parity13165CVE}
	checkErr := func(label string, want error) {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			t.Fatalf("%s begin tx: %v", label, err)
		}
		defer func() { _ = tx.Rollback() }()
		q := readinessSQLQueryer{database: tx}
		protected := readinessAuthorityLayoutProtected(ctx, q)
		target, err := resolveReadinessTarget(ctx, q, query, protected)
		if err != nil {
			t.Fatalf("%s resolve target: %v", label, err)
		}
		_, errDec := store.readSupplyChainImpactReadiness(ctx, q, query, target, protected, true)
		_, errMono := store.readSupplyChainImpactReadiness(ctx, q, query, target, protected, false)
		if !errors.Is(errDec, want) || !errors.Is(errMono, want) {
			t.Fatalf("%s: decomposed err=%v monolithic err=%v, want %v", label, errDec, errMono, want)
		}
	}
	checkErr("overflow", ErrReadinessSourceTargetsOverflow)

	// 2. Also insert a malformed instance -> malformed MUST precede overflow.
	if _, err := db.ExecContext(ctx, `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, claims_enabled, configuration, last_observed_at, created_at, updated_at)
VALUES ('vi-malformed-13165', 'vulnerability_intelligence', 'continuous', TRUE, TRUE, '{"targets":"not-an-array"}'::jsonb, $1, $1, $1)`, now); err != nil {
		t.Fatalf("seed malformed instance: %v", err)
	}
	checkErr("malformed-over-overflow", ErrReadinessSourceTargetsMalformed)
}

func assertAllSixUnsupportedTargetKinds(t *testing.T, snap packet.ReadinessSnapshot) {
	t.Helper()
	got := map[string]bool{}
	for _, u := range snap.UnsupportedTargets {
		got[u.TargetKind] = true
	}
	for _, kind := range []string{
		packet.UnsupportedTargetKindEcosystem,
		packet.UnsupportedTargetKindPackageManagerFile,
		packet.UnsupportedTargetKindDependencySource,
		packet.UnsupportedTargetKindSBOMTarget,
		packet.UnsupportedTargetKindPackageRegistryMetadata,
		packet.UnsupportedTargetKindImageTarget,
	} {
		if !got[kind] {
			t.Errorf("missing unsupported target kind %q in %+v", kind, snap.UnsupportedTargets)
		}
	}
}

func assertHasSource(t *testing.T, states []packet.SourceState, wantSource string) {
	t.Helper()
	for _, st := range states {
		if st.Source == wantSource {
			return
		}
	}
	t.Errorf("missing source %q in %+v", wantSource, states)
}

func mustMarshalJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent: %v", err)
	}
	return string(raw)
}

func seedDecomposedParityExtensions(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	exec := func(label, q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}
	stale := now.Add(-30 * 24 * time.Hour)

	exec("parity scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
VALUES
  ('parity-repo-13165', 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb),
  ('parity-reg-13165', 'package', 'package_registry', 'parity-reg-13165', 'package_registry', 'parity-reg-13165', $2, $2, 'active', '{}'::jsonb),
  ('parity-scan-13165', 'container_image', 'scanner_worker', 'parity-scan-13165', 'scanner_worker', 'parity-scan-13165', $2, $2, 'active', '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, parity13165RepoID, now)
	exec("parity generations", `
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES
  ('parity-repo-13165', 'gen:parity-repo-13165', 'sync', $1, $1, 'active', $1),
  ('parity-reg-13165', 'gen:parity-reg-13165', 'sync', $1, $1, 'active', $1),
  ('parity-scan-13165', 'gen:parity-scan-13165', 'sync', $1, $1, 'active', $1)`, now)
	exec("activate parity scopes", `UPDATE ingestion_scopes SET active_generation_id = 'gen:' || scope_id WHERE scope_id LIKE 'parity-%'`)

	// Repo manifest dependencies (including unsupported ecosystem + lockfile feature + dependency_source gap),
	// package consumption correlation, package registry package & warning, SBOM warning, image warning,
	// govulncheck warning, exploitability fact, and stale+fresh configured NVD/KEV source states.
	exec("parity facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('p-dep-npm', 'parity-repo-13165', 'gen:parity-repo-13165', 'content_entity', 'p-dep-npm', 'git', 'p-dep-npm', $1, $1, FALSE,
   jsonb_build_object('repo_id', $2::text, 'entity_type', 'Variable', 'entity_name', 'app-npm-1', 'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm')), fact_domain_family('content_entity')),
  ('p-dep-unsup-eco', 'parity-repo-13165', 'gen:parity-repo-13165', 'content_entity', 'p-dep-unsup-eco', 'git', 'p-dep-unsup-eco', $1, $1, FALSE,
   jsonb_build_object('repo_id', $2::text, 'entity_type', 'Variable', 'entity_name', 'odd', 'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'bazel')), fact_domain_family('content_entity')),
  ('p-dep-lock', 'parity-repo-13165', 'gen:parity-repo-13165', 'content_entity', 'p-dep-lock', 'git', 'p-dep-lock', $1, $1, FALSE,
   jsonb_build_object('repo_id', $2::text, 'entity_type', 'Variable', 'entity_name', 'patched', 'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm', 'package_manager_flavor', 'yarn_berry', 'lockfile_unsupported_feature', 'patch_protocol')), fact_domain_family('content_entity')),
  ('p-dep-vcs', 'parity-repo-13165', 'gen:parity-repo-13165', 'content_entity', 'p-dep-vcs', 'git', 'p-dep-vcs', $1, $1, FALSE,
   jsonb_build_object('repo_id', $2::text, 'entity_type', 'Variable', 'entity_name', 'gitdep', 'entity_metadata', jsonb_build_object('config_kind', 'vcs_dependency', 'package_manager', 'npm')), fact_domain_family('content_entity')),
  ('p-corr-npm', 'parity-repo-13165', 'gen:parity-repo-13165', 'reducer_package_consumption_correlation', 'p-corr-npm', 'reducer', 'p-corr-npm', $1, $1, FALSE,
   jsonb_build_object('repository_id', $2::text, 'package_id', $3::text, 'ecosystem', 'npm', 'package_name', 'app-npm-1'), fact_domain_family('reducer_package_consumption_correlation')),
  ('p-reg-pkg', 'parity-reg-13165', 'gen:parity-reg-13165', 'package_registry.package', 'p-reg-pkg', 'package_registry', 'p-reg-pkg', $1, $1, FALSE,
   jsonb_build_object('package_id', $3::text, 'ecosystem', 'npm', 'package_manager', 'npm', 'raw_name', 'app-npm-1', 'normalized_name', 'app-npm-1'), fact_domain_family('package_registry.package')),
  ('p-reg-warn', 'parity-reg-13165', 'gen:parity-reg-13165', 'package_registry.warning', 'p-reg-warn', 'package_registry', 'p-reg-warn', $1, $1, FALSE,
   jsonb_build_object('warning_code', 'metadata_too_large', 'package_id', $3::text, 'ecosystem', 'npm'), fact_domain_family('package_registry.warning')),
  ('p-sbom-warn', 'target-sbom-13146', 'gen:target-sbom-13146', 'sbom.warning', 'p-sbom-warn', 'sbom_document', 'p-sbom-warn', $1, $1, FALSE,
   jsonb_build_object('document_id', 'doc-13146', 'reason', 'unsupported_field'), fact_domain_family('sbom.warning')),
  ('p-img-warn', 'parity-scan-13165', 'gen:parity-scan-13165', 'scanner_worker.warning', 'p-img-warn', 'scanner_worker', 'p-img-warn', $1, $1, FALSE,
   jsonb_build_object('target_kind', 'image', 'reason', 'analyzer_not_configured', 'image_digest', $4::text, 'image_ref', $5::text), fact_domain_family('scanner_worker.warning')),
  ('p-govuln-warn', 'parity-scan-13165', 'gen:parity-scan-13165', 'scanner_worker.warning', 'p-govuln-warn', 'scanner_worker', 'p-govuln-warn', $1, $1, FALSE,
   jsonb_build_object('analyzer', 'go_reachability', 'repository_id', $2::text, 'reason', 'toolchain_unsupported'), fact_domain_family('scanner_worker.warning')),
  ('p-kev-fact', 'target-vi-13146', 'gen:target-vi-13146', 'vulnerability.known_exploited', 'p-kev-fact', 'vulnerability_intelligence', 'p-kev-fact', $7, $7, FALSE,
   jsonb_build_object('cve_id', $6::text), fact_domain_family('vulnerability.known_exploited')),
  ('p-adv-ghsa', 'target-vi-13146', 'gen:target-vi-13146', 'vulnerability.affected_package', 'p-adv-ghsa', 'vulnerability_intelligence', 'p-adv-ghsa', $1, $1, FALSE,
   jsonb_build_object('cve_id', $6::text, 'ghsa_id', $8::text, 'package_id', $3::text, 'ecosystem', 'npm', 'package_name', 'app-npm-1'), fact_domain_family('vulnerability.affected_package'))`,
		now, parity13165RepoID, parity13165PkgID, bothAnchorTargetDigest, bothAnchorTargetRef, parity13165CVE, stale, parity13165Advisory)

	// Add stale NVD + fresh KEV configured targets on vi-13146 for CVE-2026-9001.
	exec("configured targets", `
UPDATE collector_instances
SET configuration = jsonb_set(configuration, '{component_config,targets}', jsonb_build_array(
    jsonb_build_object('scope_id', 'vuln-intel://nvd/parity-13165', 'source', 'nvd', 'cve_ids', jsonb_build_array($1::text)),
    jsonb_build_object('scope_id', 'vuln-intel://cisa-kev/parity-13165', 'source', 'cisa_kev')
))
WHERE instance_id = 'vi-13146'`, parity13165CVE)
	exec("configured states", `
INSERT INTO vulnerability_source_states (collector_instance_id, scope_id, source, ecosystem, freshness_state, terminal_status, last_attempt_at, last_success_at, updated_at)
VALUES
  ('vi-13146', 'vuln-intel://nvd/parity-13165', 'nvd', '', 'stale', 'succeeded', $1, $1, $1),
  ('vi-13146', 'vuln-intel://cisa-kev/parity-13165', 'cisa_kev', '', 'fresh', 'succeeded', $2, $2, $2)`, stale, now)

	if err := storagepostgres.BackfillPackageManifestConsumptionKeys(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("BackfillPackageManifestConsumptionKeys: %v", err)
	}
	exec("analyze", `ANALYZE`)
}
