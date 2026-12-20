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

func openFileRepoIDLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "factimpact_file_repo_id", applyFileRepoIDLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	seedFileRepoIDLiveCorpus(t, ctx, db)
	return ctx, db
}

func applyFileRepoIDLiveSchema(ctx context.Context, db *sql.DB) error {
	var jstsIdx string
	for _, idx := range factimpact.NewIndexes() {
		if idx.Name == factimpact.IndexJSTSReachabilityRepoFile {
			jstsIdx = strings.Replace(idx.Statement, "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ", 1)
			break
		}
	}
	if jstsIdx == "" {
		return fmt.Errorf("index %s not found in NewIndexes()", factimpact.IndexJSTSReachabilityRepoFile)
	}
	stmts := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY,
			scope_kind TEXT NOT NULL,
			source_system TEXT NOT NULL,
			source_key TEXT NOT NULL,
			parent_scope_id TEXT NULL,
			collector_kind TEXT NOT NULL,
			partition_key TEXT NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL,
			active_generation_id TEXT NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX scope_generations_scope_generation_idx ON scope_generations (scope_id, generation_id) INCLUDE (ingested_at)`,
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL,
			domain_family TEXT NOT NULL DEFAULT 'code',
			stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0',
			collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0,
			source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL,
			source_fact_key TEXT NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		`CREATE INDEX fact_records_collector_status_active_idx ON fact_records (scope_id, generation_id, source_system, fact_kind, observed_at DESC, ingested_at DESC) WHERE is_tombstone = FALSE`,
		jstsIdx,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply DDL: %w\nSQL:\n%s", err, stmt)
		}
	}
	return nil
}

func seedFileRepoIDLiveCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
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
	seedRepoWithGenerations := func(scopeID, repoID string, supersededCount, jstsPerGen, nonJSTSPerGen int) {
		t.Helper()
		var gens []struct{ id, status string }
		for g := 1; g <= supersededCount; g++ {
			gens = append(gens, struct{ id, status string }{fmt.Sprintf("%s:gen:%02d", scopeID, g), "superseded"})
		}
		activeGen := fmt.Sprintf("%s:gen:active", scopeID)
		gens = append(gens, struct{ id, status string }{activeGen, "active"})
		seedScope(scopeID, activeGen, "active", gens)

		// Bulk insert JS/TS files (covering all 4 languages, parsed_file_data vs top-level fallback, mixed case),
		// non-JS/TS files, and tombstoned JS/TS files across every generation.
		for gi, g := range gens {
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
				SELECT
					format('%s:jsts:%s:%s', $1::text, $2::text, n),
					$1::text, $2::text, 'file',
					format('stable:%s:%s:jsts:%s', $1::text, $2::text, n),
					'git', format('src/f_%s.ts', n),
					now(), now(), FALSE,
					CASE (n % 5)
						WHEN 0 THEN jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'JavaScript'))
						WHEN 1 THEN jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'jsx'))
						WHEN 2 THEN jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'TypeScript'))
						WHEN 3 THEN jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'tsx'))
						ELSE jsonb_build_object('repo_id', $3::text, 'language', 'typescript')
					END
				FROM generate_series(1, $4::int) AS n`, scopeID, g.id, repoID, jstsPerGen)
			if nonJSTSPerGen > 0 {
				exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
					SELECT
						format('%s:other:%s:%s', $1::text, $2::text, n),
						$1::text, $2::text, 'file',
						format('stable:%s:%s:other:%s', $1::text, $2::text, n),
						'git', format('src/g_%s.go', n),
						now(), now(), FALSE,
						jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', CASE WHEN n % 2 = 0 THEN 'go' ELSE 'python' END))
					FROM generate_series(1, $4::int) AS n`, scopeID, g.id, repoID, nonJSTSPerGen)
			}
			// Tombstoned JS/TS file in each generation + non-file fact carrying repo_id.
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
				VALUES
					($1::text || ':tomb:' || $2::text, $1::text, $2::text, 'file', 'stable:tomb:' || $2::text, 'git', 'src/tomb.ts', now(), now(), TRUE,
						jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'typescript'))),
					($1::text || ':repo:' || $2::text, $1::text, $2::text, 'repository', 'stable:repo:' || $2::text, 'git', 'repo:' || $4::int::text, now(), now(), FALSE,
						jsonb_build_object('repo_id', $3::text, 'parsed_file_data', jsonb_build_object('language', 'typescript')))`,
				scopeID, g.id, repoID, gi)
		}
	}

	// Primary target repos with 15 superseded + 1 active generation each (16 generations total).
	seedRepoWithGenerations("git:alpha", "repo:alpha", 15, 25, 10)
	seedRepoWithGenerations("git:beta", "repo:beta", 15, 20, 10)
	// Multi-scope repo: two active scopes plus a third scope with no active generation (forces recursive loose scan hops).
	seedRepoWithGenerations("git:multi:01", "repo:multi", 10, 12, 4)
	seedRepoWithGenerations("git:multi:02", "repo:multi", 10, 12, 4)
	seedScope("git:multi:03", "", "pending", []struct{ id, status string }{{"git:multi:03:gen:01", "superseded"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('git:multi:03:f1', 'git:multi:03', 'git:multi:03:gen:01', 'file', 'stable:m3:f1', 'git', 'src/m3.ts', now(), now(), FALSE,
			jsonb_build_object('repo_id', 'repo:multi', 'parsed_file_data', jsonb_build_object('language', 'typescript')))`)

	// Derived scopes: one dedicated repo and one sharing repo:alpha (proves ProtectedStaticBranches drops only derived).
	seedRepoWithGenerations("image://derived/sha256:aaa", "repo:derived", 3, 5, 2)
	seedRepoWithGenerations("image://derived/sha256:bbb", "repo:alpha", 3, 5, 2)

	// Scope with NULL active_generation_id.
	seedScope("git:inactive", "", "pending", []struct{ id, status string }{{"git:inactive:gen:01", "pending"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('git:inactive:f1', 'git:inactive', 'git:inactive:gen:01', 'file', 'stable:in:f1', 'git', 'src/in.ts', now(), now(), FALSE,
			jsonb_build_object('repo_id', 'repo:inactive', 'parsed_file_data', jsonb_build_object('language', 'typescript')))`)

	// Scope whose active_generation_id points to a generation whose status != 'active'.
	seedScope("git:mismatched", "git:mismatched:gen:01", "active", []struct{ id, status string }{{"git:mismatched:gen:01", "superseded"}})
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('git:mismatched:f1', 'git:mismatched', 'git:mismatched:gen:01', 'file', 'stable:mis:f1', 'git', 'src/mis.ts', now(), now(), FALSE,
			jsonb_build_object('repo_id', 'repo:mismatched', 'parsed_file_data', jsonb_build_object('language', 'typescript')))`)

	// Background noise repos so fact_records has enough rows for realistic selectivity and index preference.
	for i := 1; i <= 20; i++ {
		seedRepoWithGenerations(fmt.Sprintf("git:noise:%02d", i), fmt.Sprintf("repo:noise:%02d", i), 14, 15, 5)
	}

	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`)
}

func legacyFileRepoIDSQL(protected bool) string {
	filters := []string{
		"fact.fact_kind = '" + factimpact.KindFile + "'",
		"fact.is_tombstone = FALSE",
		factimpact.JSTSLanguagePredicate,
		"fact.payload->>'repo_id' = ANY($1::text[])",
	}
	if protected {
		filters = append([]string{
			"fact.scope_id NOT LIKE 'image://derived/%'",
			"fact.fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited')",
		}, filters...)
	}
	return "WITH candidate AS MATERIALIZED (\n    SELECT fact.fact_id, fact.fact_kind, fact.scope_id, fact.generation_id\n" +
		"    FROM fact_records AS fact\n    WHERE " + strings.Join(filters, "\n      AND ") + "\n),\n" + `active AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM (SELECT DISTINCT candidate.scope_id, candidate.generation_id FROM candidate) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
)
SELECT fact.fact_id, fact.fact_kind
FROM candidate AS fact
JOIN active AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id`
}

func fileRepoIDBranchNamed(t *testing.T, name string) factimpact.Branch {
	t.Helper()
	for _, b := range factimpact.Branches() {
		if b.Name == name {
			return b
		}
	}
	t.Fatalf("factimpact.Branches() missing %s", name)
	return factimpact.Branch{}
}

func protectedBranchNamed(t *testing.T, name string) factimpact.Branch {
	t.Helper()
	for _, b := range factimpact.ProtectedStaticBranches() {
		if b.Name == name {
			return b
		}
	}
	t.Fatalf("ProtectedStaticBranches() missing %s", name)
	return factimpact.Branch{}
}

func TestFileRepoIDLiveDifferentialAgainstLegacy(t *testing.T) {
	ctx, db := openFileRepoIDLiveDB(t)

	variants := []struct {
		name      string
		newSQL    string
		legacySQL string
	}{
		{
			name:      "standard",
			newSQL:    fileRepoIDBranchNamed(t, "file_repo_id").SQL,
			legacySQL: legacyFileRepoIDSQL(false),
		},
		{
			name:      "protected_static",
			newSQL:    protectedBranchNamed(t, "file_repo_id").SQL,
			legacySQL: legacyFileRepoIDSQL(true),
		},
	}

	cases := []struct {
		name     string
		repoIDs  []string
		wantStd  int
		wantProt int
	}{
		{
			name:     "multi_repo_with_derived_inactive_mismatched_missing",
			repoIDs:  []string{"repo:alpha", "repo:beta", "repo:multi", "repo:derived", "repo:inactive", "repo:mismatched", "repo:missing"},
			wantStd:  25 + 5 + 20 + 12 + 12 + 5, // git:alpha + derived:bbb + git:beta + multi:01 + multi:02 + derived:aaa
			wantProt: 25 + 20 + 12 + 12,         // derived:bbb and derived:aaa excluded
		},
		{
			name:     "duplicate_repo_ids",
			repoIDs:  []string{"repo:alpha", "repo:alpha", "repo:multi", "repo:multi"},
			wantStd:  25 + 5 + 12 + 12,
			wantProt: 25 + 12 + 12,
		},
		{
			name:     "derived_only_repo",
			repoIDs:  []string{"repo:derived"},
			wantStd:  5,
			wantProt: 0,
		},
		{
			name:     "empty_repo_list",
			repoIDs:  []string{},
			wantStd:  0,
			wantProt: 0,
		},
	}

	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					var newMinusLegacy, legacyMinusNew, newCount int
					diffNewMinusLegacy := fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) AS d", variant.newSQL, variant.legacySQL)
					diffLegacyMinusNew := fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) AS d", variant.legacySQL, variant.newSQL)
					countNew := fmt.Sprintf("SELECT count(*) FROM (%s) AS q", variant.newSQL)

					if err := db.QueryRowContext(ctx, diffNewMinusLegacy, tc.repoIDs).Scan(&newMinusLegacy); err != nil {
						t.Fatalf("new EXCEPT ALL legacy: %v", err)
					}
					if err := db.QueryRowContext(ctx, diffLegacyMinusNew, tc.repoIDs).Scan(&legacyMinusNew); err != nil {
						t.Fatalf("legacy EXCEPT ALL new: %v", err)
					}
					if err := db.QueryRowContext(ctx, countNew, tc.repoIDs).Scan(&newCount); err != nil {
						t.Fatalf("count new: %v", err)
					}
					wantCount := tc.wantStd
					if variant.name == "protected_static" {
						wantCount = tc.wantProt
					}
					if newMinusLegacy != 0 || legacyMinusNew != 0 {
						t.Fatalf("EXCEPT ALL mismatch: new-legacy=%d legacy-new=%d (newCount=%d)", newMinusLegacy, legacyMinusNew, newCount)
					}
					if newCount != wantCount {
						t.Fatalf("row count = %d, want %d", newCount, wantCount)
					}
					t.Logf("%s/%s: EXCEPT ALL = 0/0, rows = %d", variant.name, tc.name, newCount)
				})
			}
		})
	}
}

type fileRepoIDPlanNode struct {
	NodeType    string               `json:"Node Type"`
	Relation    string               `json:"Relation Name"`
	IndexName   string               `json:"Index Name"`
	IndexCond   string               `json:"Index Cond"`
	ActualRows  float64              `json:"Actual Rows"`
	ActualLoops float64              `json:"Actual Loops"`
	SharedHit   int64                `json:"Shared Hit Blocks"`
	SharedRead  int64                `json:"Shared Read Blocks"`
	Plans       []fileRepoIDPlanNode `json:"Plans"`
}

type fileRepoIDPlanRoot struct {
	Plan fileRepoIDPlanNode `json:"Plan"`
}

func collectFileRepoIDPlanNodes(node fileRepoIDPlanNode, out *[]fileRepoIDPlanNode) {
	*out = append(*out, node)
	for _, child := range node.Plans {
		collectFileRepoIDPlanNodes(child, out)
	}
}

func explainFileRepoIDPlan(t *testing.T, ctx context.Context, db *sql.DB, mode, query string, repoIDs []string) (fileRepoIDPlanNode, []fileRepoIDPlanNode, string) {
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
	stmtName := "file_repo_id_plan_guard"
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" (text[]) AS "+query); err != nil {
		t.Fatalf("PREPARE %s: %v\nSQL:\n%s", mode, err, query)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	quoted := make([]string, len(repoIDs))
	for i, id := range repoIDs {
		quoted[i] = "'" + strings.ReplaceAll(id, "'", "''") + "'"
	}
	argLiteral := "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
	var rawJSON []byte
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE "+stmtName+"("+argLiteral+")").Scan(&rawJSON); err != nil {
		t.Fatalf("EXPLAIN (%s): %v", mode, err)
	}
	var roots []fileRepoIDPlanRoot
	if err := json.Unmarshal(rawJSON, &roots); err != nil || len(roots) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON: err=%v len=%d", err, len(roots))
	}
	var nodes []fileRepoIDPlanNode
	collectFileRepoIDPlanNodes(roots[0].Plan, &nodes)
	return roots[0].Plan, nodes, string(rawJSON)
}

func TestFileRepoIDLivePlanGuard(t *testing.T) {
	ctx, db := openFileRepoIDLiveDB(t)
	repoIDs := []string{"repo:alpha", "repo:beta", "repo:multi"}

	variants := []struct {
		name      string
		sql       string
		legacySQL string
	}{
		{"standard", fileRepoIDBranchNamed(t, "file_repo_id").SQL, legacyFileRepoIDSQL(false)},
		{"protected_static", protectedBranchNamed(t, "file_repo_id").SQL, legacyFileRepoIDSQL(true)},
	}

	for _, variant := range variants {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			t.Run(variant.name+"/"+mode, func(t *testing.T) {
				root, nodes, _ := explainFileRepoIDPlan(t, ctx, db, mode, variant.sql, repoIDs)
				legacyRoot, _, _ := explainFileRepoIDPlan(t, ctx, db, mode, variant.legacySQL, repoIDs)

				var hasRecursiveUnion bool
				var hasLooseBase, hasLooseStep, hasThreeColProbe bool
				var factScans []string
				for _, node := range nodes {
					if node.NodeType == "Recursive Union" {
						hasRecursiveUnion = true
					}
					if node.Relation == "fact_records" || strings.HasPrefix(node.IndexName, "fact_records") {
						factScans = append(factScans, fmt.Sprintf("%s on %s cond=%q rows=%.0f loops=%.0f",
							node.NodeType, node.IndexName, node.IndexCond, node.ActualRows, node.ActualLoops))
						if node.NodeType == "Seq Scan" {
							t.Errorf("forbidden Seq Scan on fact_records")
						}
						if node.IndexName != factimpact.IndexJSTSReachabilityRepoFile {
							t.Errorf("fact_records read used %q, want exclusively %q (node=%s cond=%q)",
								node.IndexName, factimpact.IndexJSTSReachabilityRepoFile, node.NodeType, node.IndexCond)
						}
						hasRepo := strings.Contains(node.IndexCond, "repo_id")
						hasScopeEq := strings.Contains(node.IndexCond, "scope_id =")
						hasScopeGt := strings.Contains(node.IndexCond, "scope_id >")
						hasGenEq := strings.Contains(node.IndexCond, "generation_id =")
						if hasRepo && !hasScopeEq && !hasScopeGt && !hasGenEq {
							hasLooseBase = true
						}
						if hasRepo && hasScopeGt {
							hasLooseStep = true
						}
						if hasRepo && hasScopeEq && hasGenEq {
							hasThreeColProbe = true
						}
					}
				}
				if !hasRecursiveUnion {
					t.Errorf("plan missing Recursive Union for loose index scan")
				}
				if !hasLooseBase || !hasLooseStep {
					t.Errorf("plan missing recursive loose index scan probes on %s (base=%v step=%v); scans=%v",
						factimpact.IndexJSTSReachabilityRepoFile, hasLooseBase, hasLooseStep, factScans)
				}
				if !hasThreeColProbe {
					t.Errorf("plan missing 3-column (repo_id, scope_id, generation_id) probe on %s; scans=%v",
						factimpact.IndexJSTSReachabilityRepoFile, factScans)
				}
				newBuffers := root.SharedHit + root.SharedRead
				legacyBuffers := legacyRoot.SharedHit + legacyRoot.SharedRead
				t.Logf("%s/%s: new_buffers=%d legacy_buffers=%d fact_scans=%s",
					variant.name, mode, newBuffers, legacyBuffers, strings.Join(factScans, " | "))
				if newBuffers >= legacyBuffers {
					t.Errorf("expected loose scan + active-generation probe buffers (%d) < legacy anchored buffers (%d)", newBuffers, legacyBuffers)
				}
			})
		}
	}
}
