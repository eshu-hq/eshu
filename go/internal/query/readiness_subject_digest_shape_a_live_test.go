// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	shapeATargetDigest   = "sha256:12268aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shapeATargetImageRef = "ghcr.io/eshu/shape-a:12268"
	shapeATargetPkgID    = "npm://registry.npmjs.org/lodash"
	shapeATargetCVE      = "CVE-2026-12268"
	shapeATargetRepo     = "repository:shape-a-consuming-one"
)

// TestSupplyChainImpactReadinessSubjectDigestShapeALive proves #12268 on a
// disposable PostgreSQL 18 database: pure SubjectDigest and ImageRef readiness
// queries (both ListReadinessQuery and listCurrentReadinessQuery, under both
// custom and generic plans) never probe package_manifest_consumption_keys or
// scan package_registry_active, drive scanner_worker CTEs via
// scope.collector_kind = 'scanner_worker', use workflow_runs_vuln_intel_latest_idx
// for latest_vulnerability_planner_runs, and preserve 0-diff row parity across
// all anchored combinations.
func TestSupplyChainImpactReadinessSubjectDigestShapeALive(t *testing.T) {
	dsn, optIn := os.Getenv("ESHU_POSTGRES_TEST_DSN"), os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if strings.TrimSpace(dsn) == "" {
		dsn = os.Getenv("ESHU_POSTGRES_DSN")
	}
	if strings.TrimSpace(dsn) == "" {
		dsn, optIn = os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"), os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE")
	}
	ctx, database := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 4*time.Minute)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	seedShapeAFixture(t, ctx, database)

	imageScopes := []struct {
		name  string
		query impact.ReadinessQuery
	}{
		{"SubjectDigest", impact.ReadinessQuery{SubjectDigest: shapeATargetDigest}},
		{"ImageRef", impact.ReadinessQuery{ImageRef: shapeATargetImageRef}},
	}
	parityCases := []struct {
		name  string
		query impact.ReadinessQuery
	}{
		{"PackageID", impact.ReadinessQuery{PackageID: shapeATargetPkgID}},
		{"CVEID", impact.ReadinessQuery{CVEID: shapeATargetCVE}},
		{"RepositoryID", impact.ReadinessQuery{RepositoryID: shapeATargetRepo}},
		{"PackageID+RepositoryID", impact.ReadinessQuery{PackageID: shapeATargetPkgID, RepositoryID: shapeATargetRepo}},
		{"SubjectDigest+RepositoryID", impact.ReadinessQuery{SubjectDigest: shapeATargetDigest, RepositoryID: shapeATargetRepo}},
	}
	for _, variant := range []struct {
		name        string
		forceLegacy bool
		wantArgs    int
	}{
		{"ListReadinessQuery", true, 25},
		{"listCurrentReadinessQuery", false, 31},
	} {
		t.Run(variant.name, func(t *testing.T) {
			for _, scope := range imageScopes {
				snap, statement, args := captureReadinessExecution(t, ctx, database, variant.forceLegacy, variant.wantArgs, scope.query)
				assertShapeAImageSnapshot(t, scope.name, snap)
				for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
					plan, planMs, execMs := explainReadinessJSON(t, ctx, database, mode, statement, args)
					t.Logf("%s %s %s planning=%.2fms execution=%.2fms", variant.name, scope.name, mode, planMs, execMs)
					assertShapeAPlan(t, variant.name+" "+scope.name+" "+mode, plan)
				}
			}
			for _, tc := range parityCases {
				snap, statement, args := captureReadinessExecution(t, ctx, database, variant.forceLegacy, variant.wantArgs, tc.query)
				assertShapeADecoysExcluded(t, variant.name+" "+tc.name, tc.name, snap)
				preSQL, ok := derivePreShapeASQL(statement)
				if !ok {
					t.Errorf("%s %s: production readiness SQL does not yet contain Shape A gates", variant.name, tc.name)
					continue
				}
				if got, want := queryReadinessRows(t, ctx, database, statement, args), queryReadinessRows(t, ctx, database, preSQL, args); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s parity mismatch for %s:\ngot:  %#v\nwant: %#v", variant.name, tc.name, got, want)
				}
			}
		})
	}
}

func assertShapeAImageSnapshot(t *testing.T, label string, snap packet.ReadinessSnapshot) {
	t.Helper()
	counts := make(map[string]int, len(snap.EvidenceSources))
	for _, src := range snap.EvidenceSources {
		counts[src.Family] = src.FactCount
	}
	if got := counts[packet.EvidenceFamilyPackageConsumption]; got != 0 {
		t.Errorf("%s package.consumption count = %d, want 0", label, got)
	}
	for _, family := range []string{
		packet.EvidenceFamilyVulnerabilityAdvisory, packet.EvidenceFamilySBOMComponent, packet.EvidenceFamilySBOMAttestation,
		packet.EvidenceFamilyContainerImageIdentity, packet.EvidenceFamilyVulnerabilityOSPackage,
	} {
		if counts[family] <= 0 {
			t.Errorf("%s %s count = %d, want > 0", label, family, counts[family])
		}
	}
	if got := counts[packet.EvidenceFamilyScannerWorkerAnalysis]; got != 1 {
		t.Errorf("%s scanner_worker.analysis count = %d, want 1 (decoy excluded)", label, got)
	}
	if len(snap.SourceStates) == 0 || snap.SourceStates[0].Source != "osv" || len(snap.SourceSnapshots) == 0 || snap.SourceSnapshots[0].Source != "osv" {
		t.Errorf("%s expected active osv source_state + osv snapshot, got states=%+v snapshots=%+v", label, snap.SourceStates, snap.SourceSnapshots)
	}
	assertUnsupportedReasons(t, label, snap.UnsupportedTargets, "analyzer_not_configured", "image_analyzer_unsupported_target")
}

func assertShapeADecoysExcluded(t *testing.T, label, scopeName string, snap packet.ReadinessSnapshot) {
	t.Helper()
	counts := make(map[string]int, len(snap.EvidenceSources))
	for _, src := range snap.EvidenceSources {
		counts[src.Family] = src.FactCount
	}
	if scopeName == "PackageID" && counts[packet.EvidenceFamilyPackageRegistry] != 1 {
		t.Errorf("%s package.registry count = %d, want 1 (decoy excluded)", label, counts[packet.EvidenceFamilyPackageRegistry])
	}
	if scopeName == "PackageID" || scopeName == "RepositoryID" || scopeName == "PackageID+RepositoryID" {
		assertUnsupportedReasons(t, label, snap.UnsupportedTargets, "metadata_too_large", "malformed_metadata")
	}
	if strings.Contains(scopeName, "RepositoryID") {
		var govuln []packet.SourceState
		for _, st := range snap.SourceStates {
			if st.Source == "govulncheck" {
				govuln = append(govuln, st)
			}
		}
		if len(govuln) != 1 || govuln[0].LastErrorClass != "toolchain_unsupported" {
			t.Errorf("%s govulncheck source_states = %+v, want single toolchain_unsupported row", label, govuln)
		}
	}
}

func assertUnsupportedReasons(t *testing.T, label string, targets []packet.UnsupportedTarget, want, forbid string) {
	t.Helper()
	var foundWant bool
	for _, target := range targets {
		if target.Reason == forbid {
			t.Errorf("%s leaked decoy unsupported target %+v", label, target)
		}
		if target.Reason == want && target.Count == 1 {
			foundWant = true
		}
	}
	if !foundWant {
		t.Errorf("%s missing qualifying unsupported target %q in %+v", label, want, targets)
	}
}

type shapeACaptureStore struct {
	inner       db.ReadStore
	forceLegacy bool
	statement   string
	args        []any
}

func (s *shapeACaptureStore) QueryContext(ctx context.Context, q string, args ...any) (db.Rows, error) {
	return s.inner.QueryContext(ctx, q, args...)
}

func (s *shapeACaptureStore) QueryRowContext(ctx context.Context, q string, args ...any) db.Row {
	return s.inner.QueryRowContext(ctx, q, args...)
}

func (s *shapeACaptureStore) BeginReadOnlySnapshot(ctx context.Context) (db.ReadTransaction, error) {
	tx, err := s.inner.BeginReadOnlySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &shapeACaptureTx{store: s, tx: tx}, nil
}

type shapeACaptureTx struct {
	store *shapeACaptureStore
	tx    db.ReadTransaction
}

func (t *shapeACaptureTx) QueryContext(ctx context.Context, q string, args ...any) (db.Rows, error) {
	if t.store.forceLegacy && strings.Contains(q, "to_regclass('eshu_security.role_policy_state')") {
		return &singleBoolRows{}, nil
	}
	if strings.Contains(q, "scanner_worker_analysis_in_scope") {
		t.store.statement, t.store.args = q, append([]any(nil), args...)
	}
	return t.tx.QueryContext(ctx, q, args...)
}

func (t *shapeACaptureTx) QueryRowContext(ctx context.Context, q string, args ...any) db.Row {
	return t.tx.QueryRowContext(ctx, q, args...)
}
func (t *shapeACaptureTx) Commit() error   { return t.tx.Commit() }
func (t *shapeACaptureTx) Rollback() error { return t.tx.Rollback() }

type singleBoolRows struct{ done bool }

func (r *singleBoolRows) Next() bool             { ok := !r.done; r.done = true; return ok }
func (r *singleBoolRows) Scan(dest ...any) error { *dest[0].(*bool) = false; return nil }
func (r *singleBoolRows) Err() error             { return nil }
func (r *singleBoolRows) Close() error           { return nil }

func captureReadinessExecution(t *testing.T, ctx context.Context, database *sql.DB, forceLegacy bool, wantArgs int, query impact.ReadinessQuery) (packet.ReadinessSnapshot, string, []any) {
	t.Helper()
	capturer := &shapeACaptureStore{inner: storagepostgres.NewSQLReadStore(database), forceLegacy: forceLegacy}
	snap, err := impact.NewPostgresReadinessStoreWithReadStore(capturer).ReadSupplyChainImpactReadiness(ctx, query)
	if err != nil {
		t.Fatalf("ReadSupplyChainImpactReadiness(%+v): %v", query, err)
	}
	if capturer.statement == "" || len(capturer.args) != wantArgs {
		t.Fatalf("captured statement len=%d args=%d, want non-empty and %d", len(capturer.statement), len(capturer.args), wantArgs)
	}
	return snap, capturer.statement, capturer.args
}

type shapeAPlanNode struct {
	NodeType     string           `json:"Node Type"`
	RelationName string           `json:"Relation Name"`
	IndexName    string           `json:"Index Name"`
	CTEName      string           `json:"CTE Name"`
	SubplanName  string           `json:"Subplan Name"`
	Filter       string           `json:"Filter"`
	IndexCond    string           `json:"Index Cond"`
	ActualLoops  float64          `json:"Actual Loops"`
	Plans        []shapeAPlanNode `json:"Plans"`
}

func explainReadinessJSON(t *testing.T, ctx context.Context, database *sql.DB, mode, statement string, args []any) (shapeAPlanNode, float64, float64) {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	execConn := func(q string) {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %q (%s): %v", strings.Fields(q)[0], mode, err)
		}
	}
	execConn("SET plan_cache_mode = " + mode)
	defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()
	prep, exec := formatReadinessPrepareAndExecute(t, "shape_a_plan_stmt", statement, args)
	execConn(prep)
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE shape_a_plan_stmt") }()
	var raw string
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+exec).Scan(&raw); err != nil {
		t.Fatalf("explain %s: %v", mode, err)
	}
	if mode == "force_generic_plan" && !strings.Contains(raw, "$11") {
		t.Fatalf("expected generic plan ($11 parameter unbound), got custom plan")
	}
	var docs []struct {
		Plan          shapeAPlanNode `json:"Plan"`
		PlanningTime  float64        `json:"Planning Time"`
		ExecutionTime float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil || len(docs) == 0 {
		t.Fatalf("decode EXPLAIN JSON: %v", err)
	}
	return docs[0].Plan, docs[0].PlanningTime, docs[0].ExecutionTime
}

func formatReadinessPrepareAndExecute(t *testing.T, name, statement string, args []any) (string, string) {
	t.Helper()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	types, vals := make([]string, len(args)), make([]string, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			types[i], vals[i] = "text", quote(v)
		case bool:
			types[i], vals[i] = "boolean", fmt.Sprintf("%t", v)
		case time.Time:
			types[i], vals[i] = "timestamptz", quote(v.UTC().Format(time.RFC3339Nano))
		case *array.StringArray:
			val, err := driver.Valuer(v).Value()
			if err != nil {
				t.Fatalf("format array arg $%d: %v", i+1, err)
			}
			types[i], vals[i] = "text[]", quote(fmt.Sprint(val))
		default:
			t.Fatalf("arg $%d unsupported type %T", i+1, arg)
		}
	}
	return "PREPARE " + name + "(" + strings.Join(types, ", ") + ") AS " + statement,
		"EXECUTE " + name + "(" + strings.Join(vals, ", ") + ")"
}

func assertShapeAPlan(t *testing.T, label string, root shapeAPlanNode) {
	t.Helper()
	var vulnIntelIdxUsed, scannerAnalysisFilter, scannerWarningFilter bool
	hasText := func(n shapeAPlanNode, a, b string) bool {
		return (strings.Contains(n.Filter, a) && strings.Contains(n.Filter, b)) ||
			(strings.Contains(n.IndexCond, a) && strings.Contains(n.IndexCond, b))
	}
	walkShapeAPlan(root, "", func(cte string, node shapeAPlanNode) {
		if node.RelationName == "package_manifest_consumption_keys" && node.ActualLoops > 0 {
			t.Errorf("%s probed package_manifest_consumption_keys (%s, loops=%.0f)", label, node.NodeType, node.ActualLoops)
		}
		if (cte == "package_registry_active" || node.CTEName == "package_registry_active" || (cte == "package_registry_scoped" && node.RelationName == "fact_records")) && node.ActualLoops > 0 {
			t.Errorf("%s executed package_registry_active (%s, cte=%s, relation=%s, loops=%.0f)", label, node.NodeType, cte, node.RelationName, node.ActualLoops)
		}
		if (cte == "package_consumption_correlation_active" || node.CTEName == "package_consumption_correlation_active" || (cte == "package_consumption_correlation" && (node.RelationName == "fact_records" || node.RelationName == "ingestion_scopes"))) && node.ActualLoops > 0 {
			t.Errorf("%s executed package_consumption_correlation_active (%s, cte=%s, relation=%s, loops=%.0f)", label, node.NodeType, cte, node.RelationName, node.ActualLoops)
		}
		if ((cte == "package_registry_warning_active" || node.CTEName == "package_registry_warning_active") ||
			(cte == "unsupported_target_rows" && ((node.RelationName == "fact_records" && hasText(node, "package_registry.warning", "")) ||
				(node.RelationName == "ingestion_scopes" && hasText(node, "package_registry", ""))))) && node.ActualLoops > 0 {
			t.Errorf("%s executed package_registry_warning_active (%s, cte=%s, relation=%s, loops=%.0f)", label, node.NodeType, cte, node.RelationName, node.ActualLoops)
		}
		if node.IndexName == "workflow_runs_vuln_intel_latest_idx" && node.ActualLoops > 0 {
			vulnIntelIdxUsed = true
		}
		if node.RelationName == "workflow_runs" && node.NodeType == "Seq Scan" && node.ActualLoops > 0 {
			t.Errorf("%s used Seq Scan on workflow_runs (loops=%.0f)", label, node.ActualLoops)
		}
		if cte == "scanner_worker_analysis_in_scope" || cte == "scanner_worker_warning_active" {
			hasFilter := node.RelationName == "ingestion_scopes" && hasText(node, "collector_kind", "scanner_worker")
			scannerAnalysisFilter = scannerAnalysisFilter || (cte == "scanner_worker_analysis_in_scope" && hasFilter)
			scannerWarningFilter = scannerWarningFilter || (cte == "scanner_worker_warning_active" && hasFilter)
			if (node.RelationName == "fact_records" || node.RelationName == "scope_generations") && node.ActualLoops > 5 {
				t.Errorf("%s %s over-looped %s (loops=%.0f, want <= 5)", label, cte, node.RelationName, node.ActualLoops)
			}
		}
	})
	if !vulnIntelIdxUsed {
		t.Errorf("%s did not use workflow_runs_vuln_intel_latest_idx", label)
	}
	if !scannerAnalysisFilter {
		t.Errorf("%s scanner_worker_analysis_in_scope missing ingestion_scopes collector_kind='scanner_worker' filter/cond", label)
	}
	if !scannerWarningFilter {
		t.Errorf("%s scanner_worker_warning_active missing ingestion_scopes collector_kind='scanner_worker' filter/cond", label)
	}
}

func walkShapeAPlan(node shapeAPlanNode, cte string, fn func(string, shapeAPlanNode)) {
	if strings.HasPrefix(node.SubplanName, "CTE ") {
		cte = strings.TrimPrefix(node.SubplanName, "CTE ")
	}
	fn(cte, node)
	for _, child := range node.Plans {
		walkShapeAPlan(child, cte, fn)
	}
}

func derivePreShapeASQL(statement string) (string, bool) {
	replacements := []struct{ cur, old string }{
		{"WHERE $20 AND ($9 <> '' OR $10 <> '' OR $11 <> '')", "WHERE $20"},
		{"WHERE (NOT $20 OR $9 <> '' OR $10 <> '' OR $11 <> '')\n      AND ($11 = '' OR payload->>'repository_id' = $11)\n      AND (\n          NOT $20\n          OR payload->>'package_id' IN (SELECT package_id FROM target_consumption_package_ids)\n      )", "WHERE ($11 = '' OR payload->>'repository_id' = $11)\n      AND (\n          NOT $20\n          OR payload->>'package_id' IN (SELECT package_id FROM target_consumption_package_ids)\n      )"},
		{"FROM target_consumption_package_ids\n    WHERE ($9 <> '' OR $10 <> '' OR $11 <> '')", "FROM target_consumption_package_ids"},
		{"FROM package_registry_warning_active AS warn\n    WHERE ($10 <> '' OR $11 <> '') AND warn.payload->>'warning_code'", "FROM package_registry_warning_active AS warn\n    WHERE warn.payload->>'warning_code'"},
		{"FROM package_consumption_correlation_active AS consumption\n    WHERE ($10 <> '' OR $11 <> '')\n      AND (\n          ($11 <> '' AND consumption.payload->>'repository_id' = $11)\n          OR ($10 <> '' AND consumption.payload->>'package_id' = $10)\n      )", "FROM package_consumption_correlation_active AS consumption\n    WHERE ($11 <> '' AND consumption.payload->>'repository_id' = $11)\n       OR ($10 <> '' AND consumption.payload->>'package_id' = $10)"},
	}
	out := statement
	for _, r := range replacements {
		if !strings.Contains(out, r.cur) {
			return "", false
		}
		out = strings.ReplaceAll(out, r.cur, r.old)
	}
	return out, true
}

type readinessParityRow struct {
	Family      string
	Count       int
	Observed    string
	Incomp      bool
	Reasons     string
	Snapshots   sql.NullString
	States      sql.NullString
	Unsupported sql.NullString
}

func queryReadinessRows(t *testing.T, ctx context.Context, database *sql.DB, statement string, args []any) []readinessParityRow {
	t.Helper()
	rows, err := database.QueryContext(ctx, statement, args...)
	if err != nil {
		t.Fatalf("query readiness parity rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []readinessParityRow
	for rows.Next() {
		var r readinessParityRow
		var latest sql.NullTime
		var incomp sql.NullBool
		var reasons sql.NullString
		if err := rows.Scan(&r.Family, &r.Count, &latest, &incomp, &reasons, &r.Snapshots, &r.States, &r.Unsupported); err != nil {
			t.Fatalf("scan readiness parity row: %v", err)
		}
		if latest.Valid {
			r.Observed = latest.Time.UTC().Format(time.RFC3339Nano)
		}
		r.Incomp, r.Reasons = incomp.Valid && incomp.Bool, reasons.String
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate readiness parity rows: %v", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Family < out[j].Family })
	return out
}

func seedShapeAFixture(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	exec := func(q string) {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed statement failed (%s): %v", strings.Fields(q)[0], err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
         SELECT v.id, v.kind, v.sys, v.key, v.ck, v.key, now(), now(), 'active', '{}'::jsonb FROM (VALUES
           ('shape-a-repo-1','repository','git','` + shapeATargetRepo + `','git'), ('shape-a-repo-2','repository','git','repository:shape-a-consuming-two','git'),
           ('shape-a-repo-3','repository','git','repository:shape-a-unrelated','git'), ('shape-a-reg-1','source','registry','shape-a-reg-1','package_registry'),
           ('shape-a-sbom-1','source','sbom','shape-a-sbom-1','sbom'), ('shape-a-scan-1','source','scanner','shape-a-scan-1','scanner_worker'),
           ('shape-a-vuln-1','source','vulnerability_intelligence','shape-a-vuln-1','vulnerability_intelligence')
         ) AS v(id, kind, sys, key, ck)
         UNION ALL SELECT 'shape-a-noise-' || n, 'repository', 'git', 'repo:noise-' || n, 'git', 'repo:noise-' || n, now(), now(), 'active', '{}'::jsonb FROM generate_series(1, 250) AS n
         ON CONFLICT (scope_id) DO NOTHING`)
	exec(`INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
         SELECT scope_id, scope_id || '-gen', 'sync', now(), now(), 'active' FROM ingestion_scopes WHERE scope_id LIKE 'shape-a-%'`)
	exec(`UPDATE ingestion_scopes SET active_generation_id = scope_id || '-gen' WHERE scope_id LIKE 'shape-a-%'`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
         SELECT 'noise-meta-' || n, 'shape-a-noise-' || n, 'shape-a-noise-' || n || '-gen', 'repository', 'noise-meta-' || n, 'git', 'noise-meta-' || n, now(), now(), FALSE, '{}'::jsonb, fact_domain_family('repository')
         FROM generate_series(1, 250) AS n`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES
           ('shape-a-dep-1','shape-a-repo-1','shape-a-repo-1-gen','content_entity','shape-a-dep-1','git','shape-a-dep-1',now(),now(),FALSE,'{"repo_id":"` + shapeATargetRepo + `","entity_type":"Variable","entity_name":"lodash","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}'::jsonb, fact_domain_family('content_entity')),
           ('shape-a-dep-2','shape-a-repo-2','shape-a-repo-2-gen','content_entity','shape-a-dep-2','git','shape-a-dep-2',now(),now(),FALSE,'{"repo_id":"repository:shape-a-consuming-two","entity_type":"Variable","entity_name":"lodash","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}'::jsonb, fact_domain_family('content_entity')),
           ('shape-a-dep-3','shape-a-repo-3','shape-a-repo-3-gen','content_entity','shape-a-dep-3','git','shape-a-dep-3',now(),now(),FALSE,'{"repo_id":"repository:shape-a-unrelated","entity_type":"Variable","entity_name":"chalk","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}'::jsonb, fact_domain_family('content_entity')),
           ('shape-a-corr-1','shape-a-repo-1','shape-a-repo-1-gen','reducer_package_consumption_correlation','shape-a-corr-1','reducer','shape-a-corr-1',now(),now(),FALSE,'{"repository_id":"` + shapeATargetRepo + `","package_id":"` + shapeATargetPkgID + `","ecosystem":"npm"}'::jsonb, fact_domain_family('reducer_package_consumption_correlation')),
           ('shape-a-corr-2','shape-a-repo-2','shape-a-repo-2-gen','reducer_package_consumption_correlation','shape-a-corr-2','reducer','shape-a-corr-2',now(),now(),FALSE,'{"repository_id":"repository:shape-a-consuming-two","package_id":"` + shapeATargetPkgID + `","ecosystem":"npm"}'::jsonb, fact_domain_family('reducer_package_consumption_correlation')),
           ('shape-a-reg-pkg','shape-a-reg-1','shape-a-reg-1-gen','package_registry.package','shape-a-reg-pkg','package_registry','shape-a-reg-pkg',now(),now(),FALSE,'{"package_id":"` + shapeATargetPkgID + `","ecosystem":"npm","package_manager":"npm","raw_name":"lodash","normalized_name":"lodash"}'::jsonb, fact_domain_family('package_registry.package')),
           ('shape-a-reg-pkg-decoy','shape-a-repo-1','shape-a-repo-1-gen','package_registry.package','shape-a-reg-pkg-decoy','git','shape-a-reg-pkg-decoy',now(),now(),FALSE,'{"package_id":"` + shapeATargetPkgID + `","ecosystem":"npm","package_manager":"npm","raw_name":"lodash","normalized_name":"lodash"}'::jsonb, fact_domain_family('package_registry.package')),
           ('shape-a-reg-warn','shape-a-reg-1','shape-a-reg-1-gen','package_registry.warning','shape-a-reg-warn','package_registry','shape-a-reg-warn',now(),now(),FALSE,'{"warning_code":"metadata_too_large","package_id":"` + shapeATargetPkgID + `","ecosystem":"npm"}'::jsonb, fact_domain_family('package_registry.warning')),
           ('shape-a-reg-warn-decoy','shape-a-repo-1','shape-a-repo-1-gen','package_registry.warning','shape-a-reg-warn-decoy','git','shape-a-reg-warn-decoy',now(),now(),FALSE,'{"warning_code":"malformed_metadata","package_id":"` + shapeATargetPkgID + `","ecosystem":"npm"}'::jsonb, fact_domain_family('package_registry.warning')),
           ('shape-a-sbom-doc','shape-a-sbom-1','shape-a-sbom-1-gen','sbom.document','shape-a-sbom-doc','sbom','shape-a-sbom-doc',now(),now(),FALSE,'{"document_id":"doc-shape-a-12268","subject_digest":"` + shapeATargetDigest + `"}'::jsonb, fact_domain_family('sbom.document')),
           ('shape-a-sbom-comp','shape-a-sbom-1','shape-a-sbom-1-gen','sbom.component','shape-a-sbom-comp','sbom','shape-a-sbom-comp',now(),now(),FALSE,'{"document_id":"doc-shape-a-12268","package_id":"` + shapeATargetPkgID + `","purl":"pkg:npm/lodash@4.17.21","name":"lodash"}'::jsonb, fact_domain_family('sbom.component')),
           ('shape-a-sbom-att','shape-a-sbom-1','shape-a-sbom-1-gen','reducer_sbom_attestation_attachment','shape-a-sbom-att','reducer','shape-a-sbom-att',now(),now(),FALSE,'{"subject_digest":"` + shapeATargetDigest + `","statement_type":"https://in-toto.io/Statement/v1"}'::jsonb, fact_domain_family('reducer_sbom_attestation_attachment')),
           ('shape-a-scan-ana','shape-a-scan-1','shape-a-scan-1-gen','scanner_worker.analysis','shape-a-scan-ana','scanner_worker','shape-a-scan-ana',now(),now(),FALSE,'{"image_digest":"` + shapeATargetDigest + `","image_reference":"` + shapeATargetImageRef + `","analysis_status":"completed","analyzer":"ospkg"}'::jsonb, fact_domain_family('scanner_worker.analysis')),
           ('shape-a-scan-ana-decoy','shape-a-repo-1','shape-a-repo-1-gen','scanner_worker.analysis','shape-a-scan-ana-decoy','git','shape-a-scan-ana-decoy',now(),now(),FALSE,'{"image_digest":"` + shapeATargetDigest + `","image_reference":"` + shapeATargetImageRef + `","analysis_status":"completed","analyzer":"ospkg"}'::jsonb, fact_domain_family('scanner_worker.analysis')),
           ('shape-a-scan-warn','shape-a-scan-1','shape-a-scan-1-gen','scanner_worker.warning','shape-a-scan-warn','scanner_worker','shape-a-scan-warn',now(),now(),FALSE,'{"target_kind":"image","reason":"analyzer_not_configured","image_digest":"` + shapeATargetDigest + `","image_ref":"` + shapeATargetImageRef + `"}'::jsonb, fact_domain_family('scanner_worker.warning')),
           ('shape-a-scan-warn-decoy','shape-a-repo-1','shape-a-repo-1-gen','scanner_worker.warning','shape-a-scan-warn-decoy','git','shape-a-scan-warn-decoy',now(),now(),FALSE,'{"target_kind":"image","reason":"image_analyzer_unsupported_target","image_digest":"` + shapeATargetDigest + `","image_ref":"` + shapeATargetImageRef + `"}'::jsonb, fact_domain_family('scanner_worker.warning')),
           ('shape-a-govuln-warn','shape-a-scan-1','shape-a-scan-1-gen','scanner_worker.warning','shape-a-govuln-warn','scanner_worker','shape-a-govuln-warn',now(),now(),FALSE,'{"analyzer":"go_reachability","repository_id":"` + shapeATargetRepo + `","reason":"toolchain_unsupported"}'::jsonb, fact_domain_family('scanner_worker.warning')),
           ('shape-a-govuln-warn-decoy','shape-a-repo-2','shape-a-repo-2-gen','scanner_worker.warning','shape-a-govuln-warn-decoy','git','shape-a-govuln-warn-decoy',now(),now(),FALSE,'{"analyzer":"go_reachability","repository_id":"` + shapeATargetRepo + `","reason":"no_go_modules"}'::jsonb, fact_domain_family('scanner_worker.warning')),
           ('shape-a-scan-ospkg','shape-a-scan-1','shape-a-scan-1-gen','vulnerability.os_package','shape-a-scan-ospkg','scanner_worker','shape-a-scan-ospkg',now(),now(),FALSE,'{"package_name":"openssl"}'::jsonb, fact_domain_family('vulnerability.os_package')),
           ('shape-a-vuln-aff','shape-a-vuln-1','shape-a-vuln-1-gen','vulnerability.affected_package','shape-a-vuln-aff','vulnerability_intelligence','shape-a-vuln-aff',now(),now(),FALSE,'{"cve_id":"` + shapeATargetCVE + `","package_id":"` + shapeATargetPkgID + `","ecosystem":"npm","package_name":"lodash","purl":"pkg:npm/lodash@4.17.21"}'::jsonb, fact_domain_family('vulnerability.affected_package')),
           ('shape-a-vuln-osv','shape-a-vuln-1','shape-a-vuln-1-gen','vulnerability.source_snapshot','shape-a-vuln-osv','vulnerability_intelligence','shape-a-vuln-osv',now(),now(),FALSE,'{"source":"osv","ecosystem":"npm","collector_instance_id":"shape-a-osv-inst","complete":true,"result_count":0,"cache_freshness":"fresh"}'::jsonb, fact_domain_family('vulnerability.source_snapshot'))`)
	exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration, last_observed_at, created_at, updated_at)
         VALUES ('shape-a-osv-inst','vulnerability_intelligence','continuous',TRUE,'{"targets":[{"source":"osv","scope_id":"shape-a-vuln-1","ecosystem":"npm","queries":[{"package":{"name":"lodash","ecosystem":"npm"},"version":"4.17.21"}]}]}'::jsonb,now(),now(),now())`)
	exec(`INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count) VALUES (sha256('shape-a-img-set'::bytea), 'shape-a-repo-1', sha256('shape-a-img-content'::bytea), 1)`)
	exec(`INSERT INTO container_image_identity_supports (set_id, digest, support_id, image_ref, repository_id, outcome, identity_strength, canonical_writes, source_repository_ids, source_layers)
         VALUES (sha256('shape-a-img-set'::bytea), '` + shapeATargetDigest + `', sha256('shape-a-img-sup'::bytea), '` + shapeATargetImageRef + `', 'ghcr.io/eshu/shape-a', 'exact_digest', 'digest', 1, ARRAY['` + shapeATargetRepo + `'], ARRAY['observed_resource'])`)
	exec(`UPDATE container_image_identity_scope_state SET active_set_id = sha256('shape-a-img-set'::bytea), last_set_id = sha256('shape-a-img-set'::bytea), last_set_hash = sha256('shape-a-img-content'::bytea), source_system = 'git', collector_kind = 'git', source_confidence = 'inferred', source_fact_key = 'shape-a-img', observed_at = now(), ingested_at = now() WHERE scope_id = 'shape-a-repo-1'`)
	exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, requested_scope_set, requested_collector, created_at, updated_at)
         SELECT 'shape-a-run-noise-' || n, 'schedule', 'collection_complete', '{}'::jsonb, 'git', now(), now() - (n || ' minutes')::interval FROM generate_series(1, 4000) AS n
         UNION ALL
         SELECT 'shape-a-vuln-run-' || n, 'schedule', 'collection_complete', jsonb_build_object('collector_instance_id', 'vuln-inst-' || ((n % 3) + 1), 'skipped_targets', '[]'::jsonb), 'vulnerability_intelligence', now(), now() - (n || ' minutes')::interval FROM generate_series(1, 60) AS n`)
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed tx: %v", err)
	}
	if err := storagepostgres.BackfillPackageManifestConsumptionKeys(ctx, storagepostgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("BackfillPackageManifestConsumptionKeys(): %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE`); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}
}
