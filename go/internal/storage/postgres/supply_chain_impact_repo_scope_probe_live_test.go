// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openRepoScopeProbeLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "factimpact_repo_scope_probe", applyRepoScopeProbeLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	seedRepoScopeProbeLiveCorpus(t, ctx, db)
	return ctx, db
}

func impactIndexLeafSQL(name, table string) (string, error) {
	for _, idx := range factimpact.NewIndexes() {
		if idx.Name == name {
			s := strings.Replace(idx.Statement, "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ", 1)
			return strings.Replace(s, "ON fact_records (", "ON "+table+" (", 1), nil
		}
	}
	return "", fmt.Errorf("index %s not found in factimpact.NewIndexes()", name)
}

func applyRepoScopeProbeLiveSchema(ctx context.Context, db *sql.DB) error {
	payloadScopeIdx, err := impactIndexLeafSQL(factimpact.IndexRepositoryPayloadScopeID, "fact_records_reducer_derived")
	if err != nil {
		return err
	}
	repoScopeProbeIdx, err := impactIndexLeafSQL(factimpact.IndexRepositoryScopeProbe, "fact_records_reducer_derived")
	if err != nil {
		return err
	}
	stmts := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, parent_scope_id TEXT NULL, collector_kind TEXT NOT NULL,
			partition_key TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, active_generation_id TEXT NULL, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX scope_generations_scope_generation_idx ON scope_generations (scope_id, generation_id) INCLUDE (ingested_at)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL, scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL DEFAULT 'reducer_derived',
			stable_fact_key TEXT NOT NULL, schema_version TEXT NOT NULL DEFAULT '0.0.0',
			collector_kind TEXT NOT NULL DEFAULT 'unknown', fencing_token BIGINT NOT NULL DEFAULT 0,
			source_confidence TEXT NOT NULL DEFAULT 'unknown', source_system TEXT NOT NULL,
			source_fact_key TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
		`CREATE TABLE fact_records_code PARTITION OF fact_records FOR VALUES IN ('code')`,
		`CREATE TABLE fact_records_reducer_derived PARTITION OF fact_records FOR VALUES IN ('reducer_derived')`,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		`CREATE INDEX fact_records_scope_generation_keyset_idx ON fact_records (scope_id, generation_id, observed_at, fact_id)`,
		payloadScopeIdx,
		repoScopeProbeIdx,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply DDL: %w\nSQL:\n%s", err, stmt)
		}
	}
	return nil
}

func seedRepoScopeProbeLiveCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed exec failed: %v\nSQL: %s", err, query)
		}
	}
	seedScope := func(scopeID, activeGenID, scopeStatus string, gens []struct{ id, status string }) {
		t.Helper()
		var activeArg any
		if activeGenID != "" {
			activeArg = activeGenID
		}
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
			VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), $2, $3)`, scopeID, scopeStatus, activeArg)
		for _, g := range gens {
			exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
				VALUES ($1, $2, 'snapshot', now(), now(), $3)`, g.id, scopeID, g.status)
		}
	}

	// 5 monorepos packed with non-matching file/code_entity rows (30,000 rows)
	// plus 5,000 non-target correlation rows below, reproducing skewed repo
	// probes where dropping 405 forces a multi-page fallback scan.
	for i := 1; i <= 5; i++ {
		scopeID := fmt.Sprintf("git:monorepo:%02d", i)
		supGen := fmt.Sprintf("%s:gen:sup", scopeID)
		activeGen := fmt.Sprintf("%s:gen:active", scopeID)
		seedScope(scopeID, activeGen, "active", []struct{ id, status string }{
			{supGen, "superseded"},
			{activeGen, "active"},
		})
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT
				format('%s:file:%s', $1::text, n),
				$1::text, $2::text,
				CASE WHEN n % 3 = 0 THEN 'code_entity' ELSE 'file' END,
				'code',
				format('stable:%s:file:%s', $1::text, n),
				'git', format('src/f_%s.go', n),
				now(), now(), FALSE,
				jsonb_build_object('repo_id', $1::text, 'path', format('src/f_%s.go', n))
			FROM generate_series(1, 6000) AS n`, scopeID, activeGen)
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT format('%s:sup:file:%s', $1::text, n), $1::text, $2::text, 'file', 'code',
				format('stable:%s:sup:%s', $1::text, n), 'git', format('src/old_%s.go', n),
				now(), now(), FALSE, jsonb_build_object('repo_id', $1::text)
			FROM generate_series(1, 500) AS n`, scopeID, supGen)
		if i <= 2 {
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
				VALUES
					($1 || ':cons:active', $1, $2, 'reducer_package_consumption_correlation', 'stable:cons:' || $1, 'reducer', 'cons:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1)),
					($1 || ':cicd:active', $1, $2, 'reducer_ci_cd_run_correlation', 'stable:cicd:' || $1, 'reducer', 'cicd:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1)),
					($1 || ':cons:tomb', $1, $2, 'reducer_package_consumption_correlation', 'stable:cons:tomb:' || $1, 'reducer', 'cons:tomb:' || $1, now(), now(), TRUE, jsonb_build_object('scope_id', $1)),
					($1 || ':cons:sup', $1, $3, 'reducer_package_consumption_correlation', 'stable:cons:sup:' || $1, 'reducer', 'cons:sup:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1))`,
				scopeID, activeGen, supGen)
		}
	}

	// 12 regular service scopes carrying ~24 active correlation rows plus
	// tombstones and superseded rows.
	for i := 1; i <= 12; i++ {
		scopeID := fmt.Sprintf("git:svc:%02d", i)
		supGen := fmt.Sprintf("%s:gen:sup", scopeID)
		activeGen := fmt.Sprintf("%s:gen:active", scopeID)
		seedScope(scopeID, activeGen, "active", []struct{ id, status string }{
			{supGen, "superseded"},
			{activeGen, "active"},
		})
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES
				($1 || ':cons:active', $1, $2, 'reducer_package_consumption_correlation', 'stable:cons:' || $1, 'reducer', 'cons:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1)),
				($1 || ':cicd:active', $1, $2, 'reducer_ci_cd_run_correlation', 'stable:cicd:' || $1, 'reducer', 'cicd:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1)),
				($1 || ':cicd:sup', $1, $3, 'reducer_ci_cd_run_correlation', 'stable:cicd:sup:' || $1, 'reducer', 'cicd:sup:' || $1, now(), now(), FALSE, jsonb_build_object('scope_id', $1))`,
			scopeID, activeGen, supGen)
	}

	// Derived scope: included in standard repository_scope, excluded in ProtectedStaticBranches().
	seedScope("image://derived/sha256:aaa", "image://derived/sha256:aaa:gen:active", "active", []struct{ id, status string }{
		{"image://derived/sha256:aaa:gen:active", "active"},
	})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
			('derived:cons:1', 'image://derived/sha256:aaa', 'image://derived/sha256:aaa:gen:active', 'reducer_package_consumption_correlation', 'stable:d:c1', 'reducer', 'd:c1', now(), now(), FALSE, jsonb_build_object('scope_id', 'image://derived/sha256:aaa')),
			('derived:cicd:1', 'image://derived/sha256:aaa', 'image://derived/sha256:aaa:gen:active', 'reducer_ci_cd_run_correlation', 'stable:d:r1', 'reducer', 'd:r1', now(), now(), FALSE, jsonb_build_object('scope_id', 'image://derived/sha256:aaa'))`)

	// Scope with NULL active_generation_id and scope whose active generation is not status='active'.
	seedScope("git:inactive", "", "pending", []struct{ id, status string }{{"git:inactive:gen:01", "pending"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('inactive:cons:1', 'git:inactive', 'git:inactive:gen:01', 'reducer_package_consumption_correlation', 'stable:in:c1', 'reducer', 'in:c1', now(), now(), FALSE, '{}'::jsonb)`)

	seedScope("git:mismatched", "git:mismatched:gen:01", "active", []struct{ id, status string }{{"git:mismatched:gen:01", "superseded"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('mismatched:cicd:1', 'git:mismatched', 'git:mismatched:gen:01', 'reducer_ci_cd_run_correlation', 'stable:mis:r1', 'reducer', 'mis:r1', now(), now(), FALSE, '{}'::jsonb)`)

	seedScope("git:noise:correlations", "git:noise:correlations:gen:01", "active", []struct{ id, status string }{{"git:noise:correlations:gen:01", "active"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT format('noise:corr:%s', n), 'git:noise:correlations', 'git:noise:correlations:gen:01', 'reducer_package_consumption_correlation', format('stable:noise:%s', n), 'reducer', format('noise:%s', n), now(), now(), FALSE, jsonb_build_object('scope_id', 'git:noise:correlations')
		FROM generate_series(1, 5000) AS n`)

	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`)
}

func repoScopeProbeBranchSQL(t *testing.T, protected bool) string {
	t.Helper()
	branches := factimpact.Branches()
	if protected {
		branches = factimpact.ProtectedStaticBranches()
	}
	for _, b := range branches {
		if b.Name == "repository_scope" {
			return b.SQL
		}
	}
	t.Fatalf("repository_scope branch missing (protected=%v)", protected)
	return ""
}

func sqlTextArrayLiteral(values []string) string {
	if len(values) == 0 {
		return "ARRAY[]::text[]"
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}

func explainRepoScopeProbePlan(t *testing.T, ctx context.Context, db *sql.DB, mode, query string, scopes, generations []string) (fileRepoIDPlanNode, []fileRepoIDPlanNode, float64) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "RESET ALL")
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("SET plan_cache_mode = %s: %v", mode, err)
	}
	const stmtName = "repo_scope_probe_plan_guard"
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" (text[], text[]) AS "+query); err != nil {
		t.Fatalf("PREPARE %s: %v\nSQL:\n%s", mode, err, query)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	execute := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s, %s)",
		stmtName, sqlTextArrayLiteral(scopes), sqlTextArrayLiteral(generations))
	var rawJSON []byte
	if err := conn.QueryRowContext(ctx, execute).Scan(&rawJSON); err != nil {
		t.Fatalf("EXPLAIN (%s): %v", mode, err)
	}
	var roots []struct {
		Plan          fileRepoIDPlanNode `json:"Plan"`
		ExecutionTime float64            `json:"Execution Time"`
	}
	if err := json.Unmarshal(rawJSON, &roots); err != nil || len(roots) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON: err=%v len=%d", err, len(roots))
	}
	var nodes []fileRepoIDPlanNode
	collectFileRepoIDPlanNodes(roots[0].Plan, &nodes)
	return roots[0].Plan, nodes, roots[0].ExecutionTime
}

const repoScopeProbeLeafScopeGenIdx = "fact_records_reducer_derived_scope_id_generation_id_fact_ki_idx"

func isAcceptedRepoScopeProbeIndex(name string) bool {
	return name == factimpact.IndexRepositoryScopeProbe || name == repoScopeProbeLeafScopeGenIdx
}

func assertRepoScopeProbeGreenPlan(t *testing.T, nodes []fileRepoIDPlanNode) []string {
	t.Helper()
	var acceptedIndexScans, bitmapHeapScans, acceptedBitmapIndexScans int
	var scans []string
	for _, node := range nodes {
		if !strings.HasPrefix(node.Relation, "fact_records") && !strings.HasPrefix(node.IndexName, "fact_records") {
			continue
		}
		scans = append(scans, fmt.Sprintf("%s on %s/%s cond=%q rows=%.0f hit=%d read=%d",
			node.NodeType, node.Relation, node.IndexName, node.IndexCond, node.ActualRows, node.SharedHit, node.SharedRead))
		if node.Relation == "fact_records_code" {
			t.Errorf("forbidden scan of pruned partition %s", node.Relation)
		}
		if node.Relation != "" && node.Relation != "fact_records_reducer_derived" {
			t.Errorf("unexpected fact_records relation %q, want fact_records_reducer_derived only", node.Relation)
		}
		if node.NodeType == "Seq Scan" {
			t.Errorf("forbidden Seq Scan on %s", node.Relation)
		}
		if strings.Contains(node.IndexName, "keyset_idx") {
			t.Errorf("forbidden #12011 keyset fallback index %q", node.IndexName)
		}
		switch node.NodeType {
		case "Index Only Scan", "Index Scan":
			if !isAcceptedRepoScopeProbeIndex(node.IndexName) {
				t.Errorf("fact_records scan used %q (%s), want %q or %q",
					node.IndexName, node.NodeType, factimpact.IndexRepositoryScopeProbe, repoScopeProbeLeafScopeGenIdx)
			}
			if !strings.Contains(node.IndexCond, "scope_id = ANY") || !strings.Contains(node.IndexCond, "generation_id = ANY") {
				t.Errorf("Index Cond %q must bound both scope_id = ANY and generation_id = ANY", node.IndexCond)
			}
			acceptedIndexScans++
		case "Bitmap Index Scan":
			if !isAcceptedRepoScopeProbeIndex(node.IndexName) {
				t.Errorf("Bitmap Index Scan used %q, want %q or %q",
					node.IndexName, factimpact.IndexRepositoryScopeProbe, repoScopeProbeLeafScopeGenIdx)
			}
			if !strings.Contains(node.IndexCond, "scope_id = ANY") || !strings.Contains(node.IndexCond, "generation_id = ANY") {
				t.Errorf("Bitmap Index Cond %q must bound both scope_id = ANY and generation_id = ANY", node.IndexCond)
			}
			acceptedBitmapIndexScans++
		case "Bitmap Heap Scan":
			bitmapHeapScans++
		default:
			t.Errorf("unexpected fact_records scan node type %q", node.NodeType)
		}
	}
	if bitmapHeapScans > 0 && acceptedBitmapIndexScans == 0 {
		t.Errorf("Bitmap Heap Scan without accepted Bitmap Index Scan; scans=%v", scans)
	}
	if acceptedIndexScans+acceptedBitmapIndexScans == 0 {
		t.Errorf("plan did not scan fact_records_reducer_derived via an accepted index; scans=%v", scans)
	}
	return scans
}

func TestRepositoryScopeProbeLiveDifferentialAgainstNoIndexBaseline(t *testing.T) {
	ctx, db := openRepoScopeProbeLiveDB(t)
	rebuildIdx, err := impactIndexLeafSQL(factimpact.IndexRepositoryScopeProbe, "fact_records_reducer_derived")
	if err != nil {
		t.Fatal(err)
	}

	variants := []struct {
		name      string
		protected bool
	}{
		{"standard", false},
		{"protected_static", true},
	}
	cases := []struct {
		name        string
		scopes      []string
		generations []string
		wantStd     int
		wantProt    int
	}{
		{
			name:        "five_monorepos",
			scopes:      []string{"git:monorepo:01", "git:monorepo:02", "git:monorepo:03", "git:monorepo:04", "git:monorepo:05"},
			generations: []string{"git:monorepo:01:gen:active", "git:monorepo:02:gen:active", "git:monorepo:03:gen:active", "git:monorepo:04:gen:active", "git:monorepo:05:gen:active"},
			wantStd:     4,
			wantProt:    4,
		},
		{
			name:        "mixed_active_derived_inactive_mismatched_missing",
			scopes:      []string{"git:monorepo:01", "git:svc:01", "git:svc:02", "image://derived/sha256:aaa", "git:inactive", "git:mismatched", "git:missing"},
			generations: []string{"git:monorepo:01:gen:active", "git:svc:01:gen:active", "git:svc:02:gen:active", "image://derived/sha256:aaa:gen:active", "git:inactive:gen:01", "git:mismatched:gen:01", "git:missing:gen:active"},
			wantStd:     8,
			wantProt:    6,
		},
		{
			name:        "empty_arrays",
			scopes:      []string{},
			generations: []string{},
			wantStd:     0,
			wantProt:    0,
		},
	}

	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			query := repoScopeProbeBranchSQL(t, variant.protected)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					conn, err := db.Conn(ctx)
					if err != nil {
						t.Fatalf("acquire conn: %v", err)
					}
					defer func() { _ = conn.Close() }()

					if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE repo_scope_with_idx (fact_id TEXT, fact_kind TEXT)`); err != nil {
						t.Fatalf("create temp table: %v", err)
					}
					defer func() { _, _ = conn.ExecContext(ctx, `DROP TABLE IF EXISTS repo_scope_with_idx`) }()

					if _, err := conn.ExecContext(ctx, "INSERT INTO repo_scope_with_idx "+query, tc.scopes, tc.generations); err != nil {
						t.Fatalf("populate with-index rows: %v", err)
					}
					if _, err := db.ExecContext(ctx, "DROP INDEX "+factimpact.IndexRepositoryScopeProbe); err != nil {
						t.Fatalf("drop index: %v", err)
					}
					t.Cleanup(func() {
						_, _ = db.ExecContext(ctx, rebuildIdx)
						_, _ = db.ExecContext(ctx, "VACUUM ANALYZE fact_records")
					})
					if _, err := db.ExecContext(ctx, "ANALYZE fact_records"); err != nil {
						t.Fatalf("analyze after drop: %v", err)
					}

					var withMinusWithout, withoutMinusWith, withCount int
					if err := conn.QueryRowContext(ctx,
						"SELECT count(*) FROM ((SELECT fact_id, fact_kind FROM repo_scope_with_idx) EXCEPT ALL ("+query+")) AS d",
						tc.scopes, tc.generations).Scan(&withMinusWithout); err != nil {
						t.Fatalf("with EXCEPT ALL without: %v", err)
					}
					if err := conn.QueryRowContext(ctx,
						"SELECT count(*) FROM (("+query+") EXCEPT ALL (SELECT fact_id, fact_kind FROM repo_scope_with_idx)) AS d",
						tc.scopes, tc.generations).Scan(&withoutMinusWith); err != nil {
						t.Fatalf("without EXCEPT ALL with: %v", err)
					}
					if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM repo_scope_with_idx").Scan(&withCount); err != nil {
						t.Fatalf("count with-index rows: %v", err)
					}

					if _, err := db.ExecContext(ctx, rebuildIdx); err != nil {
						t.Fatalf("rebuild index: %v", err)
					}
					if _, err := db.ExecContext(ctx, "VACUUM ANALYZE fact_records"); err != nil {
						t.Fatalf("vacuum analyze after rebuild: %v", err)
					}

					wantCount := tc.wantStd
					if variant.protected {
						wantCount = tc.wantProt
					}
					if withMinusWithout != 0 || withoutMinusWith != 0 {
						t.Fatalf("EXCEPT ALL mismatch: with-without=%d without-with=%d (count=%d)", withMinusWithout, withoutMinusWith, withCount)
					}
					if withCount != wantCount {
						t.Fatalf("row count = %d, want %d", withCount, wantCount)
					}
					t.Logf("%s/%s: EXCEPT ALL = 0/0, rows = %d", variant.name, tc.name, withCount)
				})
			}
		})
	}
}

func TestRepositoryScopeProbeLivePlanGuard(t *testing.T) {
	ctx, db := openRepoScopeProbeLiveDB(t)

	monorepoScopes := []string{
		"git:monorepo:01", "git:monorepo:02", "git:monorepo:03", "git:monorepo:04", "git:monorepo:05",
	}
	monorepoGens := []string{
		"git:monorepo:01:gen:active", "git:monorepo:02:gen:active", "git:monorepo:03:gen:active", "git:monorepo:04:gen:active", "git:monorepo:05:gen:active",
	}

	greenBuffers := map[string]int64{}
	for _, variant := range []struct {
		name      string
		protected bool
	}{
		{"standard", false},
		{"protected_static", true},
	} {
		query := repoScopeProbeBranchSQL(t, variant.protected)
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			t.Run("green/"+variant.name+"/"+mode, func(t *testing.T) {
				root, nodes, execMS := explainRepoScopeProbePlan(t, ctx, db, mode, query, monorepoScopes, monorepoGens)
				scans := assertRepoScopeProbeGreenPlan(t, nodes)
				bufs := root.SharedHit + root.SharedRead
				greenBuffers[variant.name+"/"+mode] = bufs
				t.Logf("GREEN %s/%s: buffers=%d exec_ms=%.3f scans=%s", variant.name, mode, bufs, execMS, strings.Join(scans, " | "))
			})
		}
	}

	// RED unpruned control (#13035): stripping fact.domain_family = 'reducer_derived'
	// must scan fact_records_code and use strictly more buffers than the pruned plan.
	stdSQL := repoScopeProbeBranchSQL(t, false)
	const familyPred = "fact.domain_family = 'reducer_derived'\n      AND "
	if !strings.Contains(stdSQL, familyPred) {
		t.Fatalf("repository_scope SQL missing expected pruning predicate %q:\n%s", familyPred, stdSQL)
	}
	unprunedSQL := strings.Replace(stdSQL, familyPred, "", 1)
	redRoot, redNodes, redExecMS := explainRepoScopeProbePlan(t, ctx, db, "force_generic_plan", unprunedSQL, monorepoScopes, monorepoGens)
	var redScans []string
	var scannedCodeLeaf bool
	for _, node := range redNodes {
		if strings.HasPrefix(node.Relation, "fact_records") || strings.HasPrefix(node.IndexName, "fact_records") {
			if node.Relation == "fact_records_code" || strings.HasPrefix(node.IndexName, "fact_records_code") {
				scannedCodeLeaf = true
			}
			redScans = append(redScans, fmt.Sprintf("%s on %s/%s cond=%q rows=%.0f hit=%d read=%d",
				node.NodeType, node.Relation, node.IndexName, node.IndexCond, node.ActualRows, node.SharedHit, node.SharedRead))
		}
	}
	redBufs := redRoot.SharedHit + redRoot.SharedRead
	greenGenericBufs := greenBuffers["standard/force_generic_plan"]
	t.Logf("RED unpruned standard/force_generic_plan: buffers=%d exec_ms=%.3f scans=%s",
		redBufs, redExecMS, strings.Join(redScans, " | "))
	if !scannedCodeLeaf {
		t.Errorf("RED unpruned control did not scan fact_records_code; scans=%v", redScans)
	}
	if greenGenericBufs >= redBufs {
		t.Errorf("expected GREEN pruned buffers (%d) < RED unpruned buffers (%d)", greenGenericBufs, redBufs)
	}
}
