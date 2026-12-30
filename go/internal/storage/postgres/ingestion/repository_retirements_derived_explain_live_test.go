// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10054 before and after EXPLAIN of the retirement statements at 100,000 scopes on the real schema; a measurement that also needs ESHU_RETIREMENT_EXPLAIN=1, so it skips in the ordinary lane
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// retirementPlanBudgetMS fails a statement above the fenced-section bar's order
// of magnitude. The number that matters is the reported before and after.
const retirementPlanBudgetMS = 500.0

var executionTimePattern = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)

// retirementPlanSeedStatements returns the plan corpus in order. Beyond the
// 100,000 scopes, decoy generations and facts keep scope_generations and
// fact_records representative: a table holding only the target's rows makes
// a sequential scan the correct plan, which is not the shape this proof
// measures (#10054 heavy run).
// Pinned copies of fence/purge statements that moved to the retirement
// store subpackage; keep in sync with the store SQL until the store
// exports are repointed here.
const (
	retirementScopesOfReposSQLPin = `(s.partition_key = ANY($1) OR s.scope_id = ANY(ARRAY(SELECT 'go-reachability://' || derived.repo_id FROM unnest($1::text[]) AS derived(repo_id))))`
	retirementScopesOfRepoSQLPin  = `(s.partition_key = $1 OR s.scope_id = 'go-reachability://' || $1::text)`
	retirementScopeRepoIDSQLPin   = `CASE WHEN starts_with(s.scope_id, 'go-reachability://') THEN substr(s.scope_id, length('go-reachability://') + 1) ELSE s.partition_key END`

	fenceResolveScopesQuery = `SELECT s.scope_id, s.partition_key FROM ingestion_scopes AS s
		WHERE ` + retirementScopesOfReposSQLPin + ` ORDER BY s.scope_id`
	fencePrecheckGenerationsQuery = `SELECT ` + retirementScopeRepoIDSQLPin + `, count(g.generation_id)
		FROM ingestion_scopes AS s
		LEFT JOIN scope_generations AS g ON g.scope_id = s.scope_id
			AND g.status IN ('pending', 'active', 'failed')
		WHERE ` + retirementScopesOfReposSQLPin + ` GROUP BY 1`
	fencePrecheckReducerRowsQuery = `SELECT ` + retirementScopeRepoIDSQLPin + `, count(w.work_item_id)
		FROM ingestion_scopes AS s
		LEFT JOIN fact_work_items AS w ON w.scope_id = s.scope_id
			AND w.stage = 'reducer'
			AND (w.status IN ('pending', 'retrying', 'failed', 'dead_letter')
				OR (w.status IN ('claimed', 'running') AND w.claim_until <= clock_timestamp()))
		WHERE ` + retirementScopesOfReposSQLPin + ` GROUP BY 1`
	fenceLockScopesQuery = `SELECT s.scope_id FROM ingestion_scopes AS s
		WHERE ` + retirementScopesOfReposSQLPin + ` ORDER BY s.scope_id FOR NO KEY UPDATE`
	fenceNullActivePointerQuery = `UPDATE ingestion_scopes AS s SET active_generation_id = NULL
		WHERE ` + retirementScopesOfReposSQLPin
	purgeLockScopesQuery = `SELECT s.scope_id FROM ingestion_scopes AS s
		WHERE ` + retirementScopesOfRepoSQLPin + ` ORDER BY s.scope_id FOR NO KEY UPDATE NOWAIT`
	retirementCaptureScopesSQL = `SELECT s.scope_id FROM ingestion_scopes AS s
	WHERE ` + retirementScopesOfRepoSQLPin + ` ORDER BY s.scope_id`
)

func retirementPlanSeedStatements(target string) []string {
	return []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, payload)
		SELECT 'git-scope:repository:r_'||lpad(to_hex(i),8,'0'), 'repository', 'git', 'k'||i, 'git',
			'repository:r_'||lpad(to_hex(i),8,'0'), NOW(), NOW(), 'active', '{}'::jsonb FROM generate_series(1, 50000) AS i`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, payload)
		SELECT 'git-scope:repository:r_'||lpad(to_hex(i),8,'0')||'@refs/x', 'repository', 'git', 'r'||i, 'git',
			'repository:r_'||lpad(to_hex(i),8,'0'), NOW(), NOW(), 'active', '{}'::jsonb FROM generate_series(1, 25000) AS i`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, payload)
		SELECT 'go-reachability://repository:r_'||lpad(to_hex(i),8,'0'), 'scanner_worker', 'scanner_worker', 'd'||i,
			'scanner_worker', 'scanner_worker:inst:go_reachability', NOW(), NOW(), 'active', '{}'::jsonb
		FROM generate_series(1, 25000) AS i`,
		// Decoy generations: one per repository and derived scope, so the
		// precheck's generation join faces a production-shaped table.
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'plan-decoy-gen-r'||i, 'git-scope:repository:r_'||lpad(to_hex(i),8,'0'), 'snapshot', NOW(), NOW(), 'superseded', '{}'::jsonb
		FROM generate_series(1, 50000) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'plan-decoy-gen-d'||i, 'go-reachability://repository:r_'||lpad(to_hex(i),8,'0'), 'snapshot', NOW(), NOW(), 'superseded', '{}'::jsonb
		FROM generate_series(1, 25000) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'plan-gen-'||i, '` + goReachabilityScopePrefix + target + `', 'snapshot', NOW(), NOW(), 'superseded', '{}'::jsonb
		FROM generate_series(1, 50) AS i`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			source_fact_key, observed_at, ingested_at, payload, domain_family)
		SELECT 'plan-fact-'||i, '` + goReachabilityScopePrefix + target + `', 'plan-gen-'||(1 + i % 50),
			'vulnerability.go_module_evidence', 'k'||i, 'scanner_worker', 'k'||i, NOW(), NOW(), '{}'::jsonb, fact_domain_family('vulnerability.go_module_evidence')
		FROM generate_series(1, 5000) AS i`,
		// Decoy facts: 20 per other derived scope, so the target's 5,000 are
		// about 1% of the table and the count's scope prefix is selective.
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			source_fact_key, observed_at, ingested_at, payload, domain_family)
		SELECT 'plan-decoy-fact-'||i||'-'||j, 'go-reachability://repository:r_'||lpad(to_hex(i),8,'0'), 'plan-decoy-gen-d'||i,
			'vulnerability.go_module_evidence', 'd'||i||'-'||j, 'scanner_worker', 'd'||i||'-'||j, NOW(), NOW(), '{}'::jsonb, fact_domain_family('vulnerability.go_module_evidence')
		FROM generate_series(1, 25000) AS i CROSS JOIN generate_series(1, 20) AS j`,
		`ANALYZE ingestion_scopes`, `VACUUM (ANALYZE) scope_generations`, `VACUUM (ANALYZE) fact_records`,
	}
}

// seedRetirementPlanCorpus writes the plan corpus on the real schema.
func seedRetirementPlanCorpus(t *testing.T, ctx context.Context, database *sql.DB, target string) {
	t.Helper()
	for _, statement := range retirementPlanSeedStatements(target) {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed plan corpus: %v\n%s", err, statement)
		}
	}
}

// explainRetirementStatement runs EXPLAIN ANALYZE in a transaction it rolls back,
// because the locking statements take real row locks. It returns the plan text.
func explainRetirementStatement(t *testing.T, ctx context.Context, database *sql.DB, statement string, args ...any) string {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+statement, args...)
	if err != nil {
		t.Fatalf("explain: %v\n%s", err, statement)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("explain scan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	return plan.String()
}

// TestRetirementDerivedStatementPlansLive reports before and after plans for each
// statement #10054 changed, on the real schema at 100,000 scopes. The "before"
// texts are the shipped statements' previous form, kept here as the baseline.
// Enable with ESHU_RETIREMENT_EXPLAIN=1: the seed costs tens of seconds, so it does
// not run with the ordinary live suite.
func TestRetirementDerivedStatementPlansLive(t *testing.T) {
	if os.Getenv("ESHU_RETIREMENT_EXPLAIN") == "" {
		t.Skip("set ESHU_RETIREMENT_EXPLAIN=1 to run the derived-scope plan proof")
	}
	database, ctx := openIsolatedLiveDB(t, "retire_derived_plan",
		"set ESHU_POSTGRES_DSN to run the derived-scope plan proof")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	const target = "repository:r_00001000"
	seedRetirementPlanCorpus(t, ctx, database, target)
	repos := []string{target}

	for _, tt := range []struct {
		name      string
		statement string
		args      []any
	}{
		{"fence resolve before", `SELECT scope_id, partition_key FROM ingestion_scopes WHERE partition_key = ANY($1) ORDER BY scope_id`, []any{repos}},
		{"fence resolve after", fenceResolveScopesQuery, []any{repos}},
		{"fence lock before", `SELECT scope_id FROM ingestion_scopes WHERE partition_key = ANY($1) ORDER BY scope_id FOR NO KEY UPDATE`, []any{repos}},
		{"fence lock after", fenceLockScopesQuery, []any{repos}},
		{"precheck generations after", fencePrecheckGenerationsQuery, []any{repos}},
		{"precheck reducer rows after", fencePrecheckReducerRowsQuery, []any{repos}},
		{"fence null pointer after", fenceNullActivePointerQuery, []any{repos}},
		{"purge lock before", `SELECT scope_id FROM ingestion_scopes WHERE partition_key = $1 ORDER BY scope_id FOR NO KEY UPDATE NOWAIT`, []any{target}},
		{"purge lock after", purgeLockScopesQuery, []any{target}},
		{"capture after", retirementCaptureScopesSQL, []any{target}},
		{"derived fact count", purgeDerivedFactCountQuery, []any{[]string{goReachabilityScopePrefix + target}}},
		{"commit gate", derivedParentOpenRetirementQuery, []any{target}},
	} {
		plan := explainRetirementStatement(t, ctx, database, tt.statement, tt.args...)
		t.Logf("=== %s\n%s", tt.name, plan)
		// The owning fact_records_supply_chain leaf is strictly forbidden from
		// Seq Scan; unpruned sibling leaves are excused only as zero-row
		// probes. scope_generations is unpartitioned, so its ban stays exact.
		if planSeqScansOwnedLeafOrRowReturningSibling(plan, "fact_records_supply_chain") {
			t.Errorf("%s plans a Seq Scan on working fact_records leaves:\n%s", tt.name, plan)
		}
		if strings.Contains(plan, "Seq Scan on scope_generations") {
			t.Errorf("%s plans %q:\n%s", tt.name, "Seq Scan on scope_generations", plan)
		}
		match := executionTimePattern.FindStringSubmatch(plan)
		if match == nil {
			t.Fatalf("%s: no execution time in plan:\n%s", tt.name, plan)
		}
		executionMS, err := strconv.ParseFloat(match[1], 64)
		if err != nil {
			t.Fatalf("%s: parse execution time: %v", tt.name, err)
		}
		t.Logf("PLAN_MS %s %.3f", tt.name, executionMS)
		if executionMS > retirementPlanBudgetMS {
			t.Errorf("%s took %.1f ms, over the %.0f ms bar", tt.name, executionMS, retirementPlanBudgetMS)
		}
	}
}
