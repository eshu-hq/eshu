// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var (
	re12137PlanTotalCost = regexp.MustCompile(`cost=[0-9.]+\.\.([0-9.]+)`)
	re12137Arm2SeqScan   = regexp.MustCompile(`Seq Scan on ingestion_scopes[^\n]*rows=([0-9]+)[^\n]*actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9.]+)`)
)

func check11986LateralIndexPlan(plan string) error {
	if strings.Contains(plan, "Seq Scan on scope_generations") {
		return fmt.Errorf("plan Seq Scans scope_generations instead of using LATERAL index lookup")
	}
	lines := strings.Split(plan, "\n")
	var found bool
	for i, line := range lines {
		if !strings.Contains(line, "scope_generations_scope_latest_lookup_idx") {
			continue
		}
		found = true
		var scoped bool
		for _, next := range lines[i+1:] {
			trimmed := strings.TrimSpace(next)
			if trimmed == "" || strings.HasPrefix(trimmed, "->") {
				break
			}
			if strings.Contains(trimmed, "Index Cond:") && strings.Contains(trimmed, "scope_id =") {
				scoped = true
				break
			}
		}
		if !scoped {
			return fmt.Errorf("scope_generations_scope_latest_lookup_idx scan missing Index Cond referencing scope_id =")
		}
	}
	if !found {
		return fmt.Errorf("plan missing scope_generations_scope_latest_lookup_idx")
	}
	return nil
}

func open12137IsolatedSchema(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	return postgresproof.OpenIsolatedSchema(t, dsn, "p12137", func(ctx context.Context, db *sql.DB) error {
		if err := execBaselineForTest(ctx, db); err != nil {
			return fmt.Errorf("apply baseline: %w", err)
		}
		if _, err := db.ExecContext(ctx,
			"DELETE FROM ingestion_scopes WHERE scope_id IN ('eshu:global', 'synthetic:advisory-groups')",
		); err != nil {
			return fmt.Errorf("clear baseline genesis scopes: %w", err)
		}
		return nil
	})
}

func explain12137Prepared(t *testing.T, ctx context.Context, conn *sql.Conn, stmtName, query, planMode, argLiteral string) string {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("prepare %s (%s): %v", stmtName, planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin (%s): %v", planMode, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) EXECUTE "+stmtName+"("+argLiteral+")")
	if err != nil {
		t.Fatalf("explain execute %s (%s): %v", stmtName, planMode, err)
	}
	defer func() { _ = rows.Close() }()

	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return b.String()
}

func parse12137PlanMetrics(t *testing.T, plan string) (totalCost float64, arm2EstRows int, arm2ActualRows float64, hasJIT bool) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(plan), "\n")
	if len(lines) == 0 {
		t.Fatalf("empty EXPLAIN plan")
	}
	costMatch := re12137PlanTotalCost.FindStringSubmatch(lines[0])
	if len(costMatch) < 2 {
		t.Fatalf("could not parse root total cost from line %q\n%s", lines[0], plan)
	}
	var err error
	totalCost, err = strconv.ParseFloat(costMatch[1], 64)
	if err != nil {
		t.Fatalf("parse root total cost %q: %v", costMatch[1], err)
	}

	arm2Match := re12137Arm2SeqScan.FindStringSubmatch(plan)
	if len(arm2Match) < 3 {
		t.Fatalf("could not parse Arm 2 Seq Scan on ingestion_scopes from plan:\n%s", plan)
	}
	arm2EstRows, err = strconv.Atoi(arm2Match[1])
	if err != nil {
		t.Fatalf("parse Arm 2 estimated rows %q: %v", arm2Match[1], err)
	}
	arm2ActualRows, err = strconv.ParseFloat(arm2Match[2], 64)
	if err != nil {
		t.Fatalf("parse Arm 2 actual rows %q: %v", arm2Match[2], err)
	}
	for _, line := range lines {
		if strings.TrimSpace(line) == "JIT:" {
			hasJIT = true
			break
		}
	}
	return totalCost, arm2EstRows, arm2ActualRows, hasJIT
}

func assert12137ExceptAllZero(t *testing.T, ctx context.Context, db *sql.DB, label, leftQuery, rightQuery string, arg any) {
	t.Helper()
	left := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(leftQuery), ";"))
	right := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rightQuery), ";"))
	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+left+") EXCEPT ALL ("+right+")) AS d", arg).Scan(&leftOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (left-right): %v", label, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+right+") EXCEPT ALL ("+left+")) AS d", arg).Scan(&rightOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (right-left): %v", label, err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: left_only=%d right_only=%d (want 0/0)", label, leftOnly, rightOnly)
	}
}

// TestRepositoryFreshnessResolveNoJITAndEquivalenceLive is the #12137 live
// PostgreSQL proof covering:
//  1. Symmetric 0/0 EXCEPT ALL differential equivalence against the previous
//     CASE-predicated query across all repository/scope/generation/tombstone/
//     payload-identity edge cases.
//  2. Mixed-store planner estimate & no-JIT verification on the issue's
//     18,796-scope shape (17,899 vulnerability_intelligence, 818 prefixed git,
//     79 non-prefixed non-vuln) under both custom and generic prepared plans.
//  3. AC 4 multi-collector verification on a 18,796-scope store with zero
//     vulnerability_intelligence scopes and 17,899 non-prefixed non-repository
//     collector scopes (account, state_snapshot, ci_cd_run, security_alert,
//     cluster, package_registry).
func TestRepositoryFreshnessResolveNoJITAndEquivalenceLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #12137 live PostgreSQL proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	previousQuery := derivePrevious12137RepositoryFreshnessResolveQuery(t)
	now := time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

	execOn := func(t *testing.T, target *sql.DB, label, stmt string, args ...any) {
		t.Helper()
		if _, err := target.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	t.Run("differential_equivalence_across_scope_and_fact_shapes", func(t *testing.T) {
		diffDB := open12137IsolatedSchema(t, dsn)
		exec := func(label, stmt string, args ...any) {
			t.Helper()
			execOn(t, diffDB, label, stmt, args...)
		}
		// Seed diverse scopes covering:
		// - prefixed canonical git repo (active + superseded + newer pending)
		// - prefixed git repo with active_generation_id IS NULL (fallback to latest)
		// - branch-pinned repository_ref on canonical repo (must not shadow)
		// - branch-only repository_ref with no canonical scope (must return 0 rows)
		// - non-prefixed repository scope using graph_id fallback
		// - non-prefixed legacy 'repo' scope using name fallback
		// - non-prefixed empty scope_kind using repo_id
		// - non-prefixed repository scope with tombstoned repository fact
		// - non-prefixed repository scope with NULL/missing repo_id/graph_id/name
		// - vulnerability_intelligence, account, state_snapshot scopes (non-repo)
		// - unprefixed repository_ref scope (excluded by new denylist, whereas
		//   previousQuery matched it; asserted explicitly below)
		exec("diff scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES
  ('git-repository-scope:diff-canonical', 'repository', 'git', 'diff-canonical', 'git', 'p0', $1, $1, 'active', 'dg-canon-v2'),
  ('git-repository-scope:diff-null-active', 'repository', 'git', 'diff-null-active', 'git', 'p0', $1, $1, 'active', NULL),
  ('git-repository-scope:diff-canonical@release', 'repository_ref', 'git', 'diff-canonical@release', 'git', 'p0', $1::timestamptz + interval '2 hours', $1::timestamptz + interval '2 hours', 'active', 'dg-canon-ref'),
  ('git-repository-scope:diff-branch-only@main', 'repository_ref', 'git', 'diff-branch-only@main', 'git', 'p0', $1, $1, 'active', 'dg-branch-only'),
  ('custom-git:diff-graph-id', 'repository', 'git', 'diff-graph-id', 'git', 'p0', $1, $1, 'active', 'dg-graph-v1'),
  ('legacy:diff-repo-kind', 'repo', 'git', 'diff-repo-kind', 'git', 'p0', $1, $1, 'active', 'dg-repo-kind-v1'),
  ('synthetic:diff-empty-kind', '', 'synthetic', 'diff-empty-kind', 'synthetic', 'p0', $1, $1, 'active', 'dg-empty-v1'),
  ('custom-git:diff-tombstone', 'repository', 'git', 'diff-tombstone', 'git', 'p0', $1, $1, 'active', 'dg-tomb-v1'),
  ('custom-git:diff-missing-id', 'repository', 'git', 'diff-missing-id', 'git', 'p0', $1, $1, 'active', 'dg-missing-v1'),
  ('custom-git:diff-unprefixed-ref@main', 'repository_ref', 'git', 'diff-unprefixed-ref@main', 'git', 'p0', $1, $1, 'active', 'dg-unprefixed-ref-v1'),
  ('vulnerability_intelligence:diff-cve-1', 'vulnerability_intelligence', 'vulnerability_intelligence', 'diff-cve-1', 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'dg-vuln-v1'),
  ('aws:account:diff-acct-1', 'account', 'aws', 'diff-acct-1', 'aws', 'p0', $1, $1, 'active', 'dg-acct-v1'),
  ('state_snapshot:diff-state-1', 'state_snapshot', 'terraform_state', 'diff-state-1', 'terraform_state', 'p0', $1, $1, 'active', 'dg-state-v1')`, now)

		exec("diff gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES
  ('dg-canon-v1', 'git-repository-scope:diff-canonical', 'snapshot', $1::timestamptz - interval '2 hours', $1::timestamptz - interval '2 hours', 'superseded'),
  ('dg-canon-v2', 'git-repository-scope:diff-canonical', 'snapshot', $1, $1, 'active'),
  ('dg-canon-v3', 'git-repository-scope:diff-canonical', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'pending'),
  ('dg-na-v1', 'git-repository-scope:diff-null-active', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded'),
  ('dg-na-v2', 'git-repository-scope:diff-null-active', 'snapshot', $1, $1, 'pending'),
  ('dg-canon-ref', 'git-repository-scope:diff-canonical@release', 'snapshot', $1::timestamptz + interval '2 hours', $1::timestamptz + interval '2 hours', 'active'),
  ('dg-branch-only', 'git-repository-scope:diff-branch-only@main', 'snapshot', $1, $1, 'active'),
  ('dg-graph-v1', 'custom-git:diff-graph-id', 'snapshot', $1, $1, 'active'),
  ('dg-repo-kind-v1', 'legacy:diff-repo-kind', 'snapshot', $1, $1, 'active'),
  ('dg-empty-v1', 'synthetic:diff-empty-kind', 'snapshot', $1, $1, 'active'),
  ('dg-tomb-v1', 'custom-git:diff-tombstone', 'snapshot', $1, $1, 'active'),
  ('dg-missing-v1', 'custom-git:diff-missing-id', 'snapshot', $1, $1, 'active'),
  ('dg-unprefixed-ref-v1', 'custom-git:diff-unprefixed-ref@main', 'snapshot', $1, $1, 'active'),
  ('dg-vuln-v1', 'vulnerability_intelligence:diff-cve-1', 'snapshot', $1, $1, 'active'),
  ('dg-acct-v1', 'aws:account:diff-acct-1', 'snapshot', $1, $1, 'active'),
  ('dg-state-v1', 'state_snapshot:diff-state-1', 'snapshot', $1, $1, 'active')`, now)

		exec("diff facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
  ('df-canon-v1', 'git-repository-scope:diff-canonical', 'dg-canon-v1', 'repository', 'r1', 'git', 'r1', $1::timestamptz - interval '2 hours', $1, FALSE, '{"repo_id":"diff-canonical"}'::jsonb, fact_domain_family('repository')),
  ('df-canon-v2', 'git-repository-scope:diff-canonical', 'dg-canon-v2', 'repository', 'r1', 'git', 'r1', $1, $1, FALSE, '{"repo_id":"diff-canonical"}'::jsonb, fact_domain_family('repository')),
  ('df-canon-v3', 'git-repository-scope:diff-canonical', 'dg-canon-v3', 'repository', 'r1', 'git', 'r1', $1::timestamptz + interval '1 hour', $1, FALSE, '{"repo_id":"diff-canonical"}'::jsonb, fact_domain_family('repository')),
  ('df-na-v1', 'git-repository-scope:diff-null-active', 'dg-na-v1', 'repository', 'r2', 'git', 'r2', $1::timestamptz - interval '1 hour', $1, FALSE, '{"repo_id":"diff-null-active"}'::jsonb, fact_domain_family('repository')),
  ('df-na-v2', 'git-repository-scope:diff-null-active', 'dg-na-v2', 'repository', 'r2', 'git', 'r2', $1, $1, FALSE, '{"repo_id":"diff-null-active"}'::jsonb, fact_domain_family('repository')),
  ('df-canon-ref', 'git-repository-scope:diff-canonical@release', 'dg-canon-ref', 'repository', 'r3', 'git', 'r3', $1::timestamptz + interval '2 hours', $1, FALSE, '{"repo_id":"diff-canonical"}'::jsonb, fact_domain_family('repository')),
  ('df-branch-only', 'git-repository-scope:diff-branch-only@main', 'dg-branch-only', 'repository', 'r4', 'git', 'r4', $1, $1, FALSE, '{"repo_id":"diff-branch-only"}'::jsonb, fact_domain_family('repository')),
  ('df-graph', 'custom-git:diff-graph-id', 'dg-graph-v1', 'repository', 'r5', 'git', 'r5', $1, $1, FALSE, '{"graph_id":"diff-graph-id"}'::jsonb, fact_domain_family('repository')),
  ('df-repo-kind', 'legacy:diff-repo-kind', 'dg-repo-kind-v1', 'repository', 'r6', 'git', 'r6', $1, $1, FALSE, '{"name":"diff-repo-kind"}'::jsonb, fact_domain_family('repository')),
  ('df-empty', 'synthetic:diff-empty-kind', 'dg-empty-v1', 'repository', 'r7', 'synthetic', 'r7', $1, $1, FALSE, '{"repo_id":"diff-empty-kind"}'::jsonb, fact_domain_family('repository')),
  ('df-tomb', 'custom-git:diff-tombstone', 'dg-tomb-v1', 'repository', 'r8', 'git', 'r8', $1, $1, TRUE, '{"repo_id":"diff-tombstone"}'::jsonb, fact_domain_family('repository')),
  ('df-missing', 'custom-git:diff-missing-id', 'dg-missing-v1', 'repository', 'r9', 'git', 'r9', $1, $1, FALSE, '{"repo_id":null}'::jsonb, fact_domain_family('repository')),
  ('df-unprefixed-ref', 'custom-git:diff-unprefixed-ref@main', 'dg-unprefixed-ref-v1', 'repository', 'r10', 'git', 'r10', $1, $1, FALSE, '{"repo_id":"diff-unprefixed-ref"}'::jsonb, fact_domain_family('repository')),
  ('df-vuln', 'vulnerability_intelligence:diff-cve-1', 'dg-vuln-v1', 'vulnerability.cve', 'v1', 'vulnerability_intelligence', 'v1', $1, $1, FALSE, '{"cve_id":"CVE-2026-0001"}'::jsonb, fact_domain_family('vulnerability.cve')),
  ('df-acct', 'aws:account:diff-acct-1', 'dg-acct-v1', 'aws_resource', 'a1', 'aws', 'a1', $1, $1, FALSE, '{"arn":"arn:aws:iam::123:root"}'::jsonb, fact_domain_family('aws_resource')),
  ('df-state', 'state_snapshot:diff-state-1', 'dg-state-v1', 'terraform_state_resource', 's1', 'terraform_state', 's1', $1, $1, FALSE, '{"address":"aws_s3_bucket.x"}'::jsonb, fact_domain_family('terraform_state_resource'))`, now)

		cases := []struct {
			repoID   string
			wantRow  bool
			wantGen  string
			wantScop string
		}{
			{"diff-canonical", true, "dg-canon-v2", "git-repository-scope:diff-canonical"},
			{"diff-null-active", true, "dg-na-v2", "git-repository-scope:diff-null-active"},
			{"diff-branch-only", false, "", ""},
			{"diff-graph-id", true, "dg-graph-v1", "custom-git:diff-graph-id"},
			{"diff-repo-kind", true, "dg-repo-kind-v1", "legacy:diff-repo-kind"},
			{"diff-empty-kind", true, "dg-empty-v1", "synthetic:diff-empty-kind"},
			{"diff-tombstone", true, "dg-tomb-v1", "custom-git:diff-tombstone"},
			{"diff-missing-id", false, "", ""},
			{"", true, "dg-missing-v1", "custom-git:diff-missing-id"},
			{"diff-nonexistent", false, "", ""},
		}
		store := NewRepositoryFreshnessStore(SQLDB{DB: diffDB})
		for _, tc := range cases {
			assert12137ExceptAllZero(t, ctx, diffDB, "diff/"+tc.repoID, RepositoryResolveQuery, previousQuery, tc.repoID)
			gotScope, gotGen, resolved, err := store.resolveScope(ctx, tc.repoID)
			if err != nil {
				t.Fatalf("resolveScope(%q): %v", tc.repoID, err)
			}
			if resolved != tc.wantRow || gotScope != tc.wantScop || gotGen != tc.wantGen {
				t.Fatalf("resolveScope(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.repoID, gotScope, gotGen, resolved, tc.wantScop, tc.wantGen, tc.wantRow)
			}
		}

		// Intentional narrowing: unprefixed scope_kind = 'repository_ref' is now
		// excluded by Arm 2's denylist, whereas previousQuery matched it.
		gotScope, gotGen, resolved, err := store.resolveScope(ctx, "diff-unprefixed-ref")
		if err != nil {
			t.Fatalf("resolveScope(diff-unprefixed-ref): %v", err)
		}
		if resolved || gotScope != "" || gotGen != "" {
			t.Fatalf("resolveScope(diff-unprefixed-ref) = (%q, %q, %v), want (\"\", \"\", false)", gotScope, gotGen, resolved)
		}
		var prevScope, prevGen string
		if err := diffDB.QueryRowContext(ctx, previousQuery, "diff-unprefixed-ref").Scan(&prevScope, &prevGen); err != nil {
			t.Fatalf("previousQuery(diff-unprefixed-ref) expected match, got err: %v", err)
		}
		if prevScope != "custom-git:diff-unprefixed-ref@main" || prevGen != "dg-unprefixed-ref-v1" {
			t.Fatalf("previousQuery(diff-unprefixed-ref) = (%q, %q), want (custom-git:diff-unprefixed-ref@main, dg-unprefixed-ref-v1)", prevScope, prevGen)
		}
	})

	db := open12137IsolatedSchema(t, dsn)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		execOn(t, db, label, stmt, args...)
	}

	// Seed the exact 18,796-scope mixed store from issue #12137:
	// 17,899 vulnerability_intelligence + 818 prefixed git-repository-scope:* + 79 non-prefixed non-vuln
	// (40 account, 20 state_snapshot, 19 legacy repository).
	exec("mixed vuln scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vulnerability_intelligence:cve-' || g, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'gen-v-' || g || '-1'
FROM generate_series(1, 17899) g`, now)

	exec("mixed git scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'repository', 'git', 'repo-' || LPAD(g::text, 4, '0'), 'git', 'p0', $1, $1, 'active', 'gen-r-' || g || '-1'
FROM generate_series(1, 818) g`, now)

	exec("mixed non-prefixed scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT
    CASE
        WHEN g <= 40 THEN 'aws:account:' || g
        WHEN g <= 60 THEN 'state_snapshot:loc-' || g
        ELSE 'legacy-repo:' || g
    END,
    CASE
        WHEN g <= 40 THEN 'account'
        WHEN g <= 60 THEN 'state_snapshot'
        ELSE 'repository'
    END,
    CASE WHEN g <= 60 THEN 'aws' ELSE 'git' END,
    'k-' || g,
    CASE WHEN g <= 60 THEN 'aws' ELSE 'git' END,
    'p0', $1, $1, 'active', 'gen-o-' || g || '-1'
FROM generate_series(1, 79) g`, now)

	exec("mixed gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT CASE WHEN v = 1 THEN active_generation_id ELSE active_generation_id || '-old' END,
       scope_id, 'snapshot', $1::timestamptz - ((v - 1) || ' hours')::interval, $1::timestamptz - ((v - 1) || ' hours')::interval,
       CASE WHEN v = 1 THEN 'active' ELSE 'superseded' END
FROM ingestion_scopes, generate_series(1, 2) v
WHERE scope_id NOT IN ('eshu:global', 'synthetic:advisory-groups')
ON CONFLICT (generation_id) DO NOTHING`, now)

	exec("mixed repo facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-repo-' || g || '-' || v, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'),
       CASE WHEN v = 1 THEN 'gen-r-' || g || '-1' ELSE 'gen-r-' || g || '-1-old' END,
       'repository', 'repo-' || g, 'git', 'repo-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'name', 'repo-' || g), fact_domain_family('repository')
FROM generate_series(1, 818) g, generate_series(1, 2) v`, now)

	exec("mixed legacy repo facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-leg-' || g || '-' || v, 'legacy-repo:' || g,
       CASE WHEN v = 1 THEN 'gen-o-' || g || '-1' ELSE 'gen-o-' || g || '-1-old' END,
       'repository', 'leg-' || g, 'git', 'leg-' || g, $1, $1,
       jsonb_build_object('repo_id', 'legacy-repo-' || g, 'name', 'legacy-repo-' || g), fact_domain_family('repository')
FROM generate_series(61, 79) g, generate_series(1, 2) v`, now)

	exec("mixed vuln facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-v-' || g || '-' || k, 'vulnerability_intelligence:cve-' || g, 'gen-v-' || g || '-1',
       'vulnerability.cve', 'v-' || g || '-' || k, 'vulnerability_intelligence', 'v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g), fact_domain_family('vulnerability.cve')
FROM generate_series(1, 17899) g, generate_series(1, 2) k`, now)

	exec("analyze mixed", `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;`)

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Confirm PostgreSQL server has JIT enabled (jit = on, jit_above_cost <= 100000)
	// so the no-JIT assertions below cannot pass vacuously.
	var jitSetting string
	var jitAboveCost float64
	if err := conn.QueryRowContext(ctx, `SHOW jit`).Scan(&jitSetting); err != nil {
		t.Fatalf("SHOW jit: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT current_setting('jit_above_cost')::double precision`).Scan(&jitAboveCost); err != nil {
		t.Fatalf("SHOW jit_above_cost: %v", err)
	}
	t.Logf("PG18 server JIT defaults: jit=%s jit_above_cost=%.0f", jitSetting, jitAboveCost)
	if jitSetting != "on" {
		t.Fatalf("expected PostgreSQL jit=on for #12137 no-JIT proof, got %q", jitSetting)
	}
	if jitAboveCost <= 0 || jitAboveCost > 100000 {
		t.Fatalf("expected PostgreSQL jit_above_cost in (0, 100000], got %.0f", jitAboveCost)
	}

	t.Run("mixed_store_planner_estimate_and_no_jit", func(t *testing.T) {
		for _, repoID := range []string{"repo-0001", "legacy-repo-65", "repo-missing"} {
			assert12137ExceptAllZero(t, ctx, db, "mixed/"+repoID, RepositoryResolveQuery, previousQuery, repoID)
		}

		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			beforePlan := explain12137Prepared(t, ctx, conn, "stmt_12137_before", previousQuery, mode, "'repo-0001'::text")
			beforeCost, beforeEst, beforeActual, beforeJIT := parse12137PlanMetrics(t, beforePlan)
			if beforeEst < 9000 {
				t.Fatalf("expected pre-#12137 CASE predicate (%s) to overestimate Arm 2 >= 9000 rows, got %d\n%s", mode, beforeEst, beforePlan)
			}

			afterPlan := explain12137Prepared(t, ctx, conn, "stmt_12137_after", RepositoryResolveQuery, mode, "'repo-0001'::text")
			afterCost, afterEst, afterActual, afterJIT := parse12137PlanMetrics(t, afterPlan)
			t.Logf("mixed (%s): BEFORE est=%d actual=%.0f cost=%.2f jit=%v | AFTER est=%d actual=%.0f cost=%.2f jit=%v",
				mode, beforeEst, beforeActual, beforeCost, beforeJIT, afterEst, afterActual, afterCost, afterJIT)

			if afterJIT {
				t.Fatalf("mixed (%s): rewritten query triggered JIT:\n%s", mode, afterPlan)
			}
			if afterEst >= 1200 {
				t.Fatalf("mixed (%s): Arm 2 estimated %d rows, want < 1200 (CASE overestimated %d)\n%s", mode, afterEst, beforeEst, afterPlan)
			}
			if afterActual != 19 {
				t.Fatalf("mixed (%s): Arm 2 scanned %.0f actual scopes, want 19 legacy repository scopes\n%s", mode, afterActual, afterPlan)
			}
			if afterCost >= jitAboveCost {
				t.Fatalf("mixed (%s): total cost %.2f reached jit_above_cost %.0f\n%s", mode, afterCost, jitAboveCost, afterPlan)
			}
			if beforeCost <= afterCost {
				t.Fatalf("mixed (%s): expected pre-#12137 cost %.2f > rewritten cost %.2f", mode, beforeCost, afterCost)
			}
			// Prove live JIT compilation actually fires on this Postgres build when
			// cost crosses jit_above_cost: set a threshold midway between afterCost
			// and beforeCost and confirm BEFORE triggers JIT while AFTER stays JIT-free.
			contrastCutoff := (beforeCost + afterCost) / 2
			if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET jit_above_cost = %.2f", contrastCutoff)); err != nil {
				t.Fatalf("SET jit_above_cost=%.2f: %v", contrastCutoff, err)
			}
			beforeContrastPlan := explain12137Prepared(t, ctx, conn, "stmt_12137_before_jit", previousQuery, mode, "'repo-0001'::text")
			afterContrastPlan := explain12137Prepared(t, ctx, conn, "stmt_12137_after_jit", RepositoryResolveQuery, mode, "'repo-0001'::text")
			if _, err := conn.ExecContext(ctx, "RESET jit_above_cost"); err != nil {
				t.Fatalf("RESET jit_above_cost: %v", err)
			}
			_, _, _, beforeContrastJIT := parse12137PlanMetrics(t, beforeContrastPlan)
			_, _, _, afterContrastJIT := parse12137PlanMetrics(t, afterContrastPlan)
			t.Logf("mixed (%s) JIT contrast @ jit_above_cost=%.2f: beforeJIT=%v afterJIT=%v",
				mode, contrastCutoff, beforeContrastJIT, afterContrastJIT)
			if !beforeContrastJIT {
				t.Fatalf("mixed (%s): pre-#12137 query did not trigger JIT at jit_above_cost=%.2f (server lacks live JIT?):\n%s", mode, contrastCutoff, beforeContrastPlan)
			}
			if afterContrastJIT {
				t.Fatalf("mixed (%s): rewritten query triggered JIT at jit_above_cost=%.2f:\n%s", mode, contrastCutoff, afterContrastPlan)
			}
			if err := check11986LateralIndexPlan(afterPlan); err != nil {
				t.Fatalf("mixed (%s): LATERAL index guard failed: %v\n%s", mode, err, afterPlan)
			}
		}
	})

	t.Run("non_vulnerability_multi_collector_store_bounded_no_jit", func(t *testing.T) {
		// AC 4: convert all 17,899 vulnerability_intelligence scopes into six
		// non-prefixed non-repository collector scope kinds (zero vuln scopes).
		exec("reclassify vuln scopes", `
UPDATE ingestion_scopes
SET scope_kind = CASE (abs(hashtext(scope_id)) % 6)
    WHEN 0 THEN 'account'
    WHEN 1 THEN 'state_snapshot'
    WHEN 2 THEN 'ci_cd_run'
    WHEN 3 THEN 'security_alert'
    WHEN 4 THEN 'cluster'
    ELSE 'package_registry'
END
WHERE scope_kind = 'vulnerability_intelligence'`)
		exec("analyze non-vuln store", `ANALYZE ingestion_scopes;`)

		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := explain12137Prepared(t, ctx, conn, "stmt_12137_nonvuln", RepositoryResolveQuery, mode, "'repo-0001'::text")
			cost, est, actual, hasJIT := parse12137PlanMetrics(t, plan)
			t.Logf("non-vuln multi-collector (%s): est=%d actual=%.0f cost=%.2f jit=%v", mode, est, actual, cost, hasJIT)

			if hasJIT {
				t.Fatalf("non-vuln (%s): query triggered JIT:\n%s", mode, plan)
			}
			if est >= 1200 {
				t.Fatalf("non-vuln (%s): Arm 2 estimated %d rows, want < 1200 (denylist must exclude non-repo collector kinds)\n%s", mode, est, plan)
			}
			if actual != 19 {
				t.Fatalf("non-vuln (%s): Arm 2 admitted %.0f actual scopes, want 19 legacy repository scopes\n%s", mode, actual, plan)
			}
			if cost >= jitAboveCost {
				t.Fatalf("non-vuln (%s): total cost %.2f reached jit_above_cost %.0f\n%s", mode, cost, jitAboveCost, plan)
			}
			if err := check11986LateralIndexPlan(plan); err != nil {
				t.Fatalf("non-vuln (%s): LATERAL index guard failed: %v\n%s", mode, err, plan)
			}
		}
	})
}
