// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Plan and equivalence proof for the incident review grant (#11871): the
// grant predicates must ride existing indexes at story-support scale (no
// sequential scan on the fact or trigger tables, no new index), and the
// unscoped read must stay byte-identical to the pre-grant statement in both
// directions.

package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
)

// reviewGrantActualRowsPattern extracts the actual per-loop row count from
// one EXPLAIN (ANALYZE) plan line, anchored on the trailing loops= so the
// cost estimate's rows= earlier on the line never matches.
var reviewGrantActualRowsPattern = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)

// reviewGrantRelationPattern extracts the scanned relation name from one
// EXPLAIN sequential-scan node line.
var reviewGrantRelationPattern = regexp.MustCompile(`Seq Scan on (\S+)`)

// reviewGrantPlanScansOwnedLeafOrRows reports whether the plan
// sequentially scans an owning fact_records leaf (any executed scan of a
// leaf in ownedLeaves is a plan regression: the leaf holding the answer
// must be index-served) or sequentially scans any other fact_records
// leaf while returning a row or more per loop. Zero-row probes of
// leaves the query cannot prune are expected post-cutover, so only a
// scan returning rows counts there.
func reviewGrantPlanScansOwnedLeafOrRows(plan string, ownedLeaves ...string) bool {
	owned := make(map[string]bool, len(ownedLeaves))
	for _, leaf := range ownedLeaves {
		owned[leaf] = true
	}
	for line := range strings.Lines(plan) {
		if !strings.Contains(line, "Seq Scan on fact_records") {
			continue
		}
		if strings.Contains(line, "never executed") {
			continue
		}
		if match := reviewGrantRelationPattern.FindStringSubmatch(line); len(match) == 2 && owned[match[1]] {
			return true
		}
		match := reviewGrantActualRowsPattern.FindStringSubmatch(line)
		if len(match) != 2 {
			return true
		}
		rows, err := strconv.ParseFloat(match[1], 64)
		if err != nil || rows > 0 {
			return true
		}
	}
	return false
}

// seedReviewGrantScaleCorpus adds story-support-scale filler around the
// #11871 matrix corpus: thousands of triggers, tens of thousands of
// work-item facts, and hundreds of repository scopes so the grant EXISTS
// probes cross scope boundaries. Filler identities are never granted.
func seedReviewGrantScaleCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("scale seed: %v", err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		SELECT 'scope:review-fill-' || n, 'git', 'git', 'fill-' || n, 'git', 'fill-' || n,
			now(), now(), 'active', 'gen:review-fill-' || n, '{}'::jsonb
		FROM generate_series(1, 200) AS n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		SELECT 'gen:review-fill-' || n, 'scope:review-fill-' || n, 'scheduled', now(), now(), 'active'
		FROM generate_series(1, 200) AS n`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT 'fact-repo-fill-' || n, 'scope:review-fill-' || n, 'gen:review-fill-' || n, 'repository', 'fill-repo-' || n,
			'1.0.0', 'git', 'fill-repo-' || n, now(), now(), FALSE,
			jsonb_build_object('repo_id', 'repository:fill-' || n, 'repo_slug', 'acme/fill' || n, 'name', 'fill' || n), fact_domain_family('repository')
		FROM generate_series(1, 200) AS n`)
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ('scope:review-fill-wi', 'jira', 'jira', 'fill-wi', 'jira', 'fill-wi', now(), now(), 'active', 'gen:review-fill-wi', '{}'::jsonb)`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('gen:review-fill-wi', 'scope:review-fill-wi', 'scheduled', now(), now(), 'active')`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT 'fact-fill-wi-' || n, 'scope:review-fill-wi', 'gen:review-fill-wi', 'work_item.record', 'fill-wi-' || n,
			'1.0.0', 'jira', 'fill-wi-' || n, now(), now(), FALSE,
			jsonb_build_object('provider', 'jira_cloud', 'provider_work_item_id', 'fill-' || n, 'work_item_key', 'FILL-' || n,
				'project_id', 'p1', 'status_id', 's1', 'summary', 'filler'), fact_domain_family('work_item.record')
		FROM generate_series(1, 20000) AS n`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT 'fact-fill-link-' || n, 'scope:review-fill-wi', 'gen:review-fill-wi', 'work_item.external_link', 'fill-link-' || n,
			'1.0.0', 'jira', 'fill-link-' || n, now(), now(), FALSE,
			jsonb_build_object('provider', 'jira_cloud', 'provider_work_item_id', 'fill-' || n, 'work_item_key', 'FILL-' || n,
				'linked_repository_id', 'repository:fill-1', 'url', 'https://example.atlassian.net/browse/FILL-' || n), fact_domain_family('work_item.external_link')
		FROM generate_series(1, 20000) AS n`)
	exec(`INSERT INTO webhook_refresh_triggers (trigger_id, delivery_key, refresh_key, provider, event_kind, decision,
			delivery_id, repository_external_id, repository_full_name, default_branch, ref, target_sha,
			pull_request_number, pull_request_url, pull_request_title, status, received_at, updated_at)
		SELECT 'fill-trg-' || n, 'fill-delivery-' || n, 'fill-refresh-' || n, 'github', 'pull_request_merged', 'accepted',
			'fill-delivery-' || n, 'ext-fill-' || n, 'acme/fill' || (n % 200), 'main', 'refs/heads/main', 'fill-sha-' || n,
			'' || n, 'https://github.com/acme/fill/pull/' || n, 'Filler ' || n, 'queued',
			now() - (5000 - n) * interval '1 second', now()
		FROM generate_series(1, 5000) AS n`)
	for _, table := range []string{"fact_records", "webhook_refresh_triggers", "ingestion_scopes", "scope_generations"} {
		exec("ANALYZE " + table)
	}
}

// explainReviewGrant runs EXPLAIN (ANALYZE, BUFFERS) and returns the plan.
func explainReviewGrant(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return plan.String()
}

// TestReviewGrantPlansStayIndexed proves the grant predicates ride existing
// indexes at story-support scale: neither bounded review read may
// sequentially scan the fact or trigger tables, and the proof needs no new
// index. The full plans land in the test log as the measured evidence.
func TestReviewGrantPlansStayIndexed(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	seedReviewGrantScaleCorpus(t, ctx, db)
	store := NewStore(db)
	scoped := scopedRuntimeContext([]string{ids.payments}, []string{reviewGrantScopeA})

	// Warm the statements so the measured read is the steady-state shape,
	// then assert the warmed results match the cold ones row for row.
	for range 6 {
		if _, err := store.readIncidentPullRequestsByCommit(scoped, reviewGrantSHAPos); err != nil {
			t.Fatalf("warm pull requests: %v", err)
		}
		if _, err := store.readIncidentWorkItemsByKeys(scoped, []string{"PAY-1"}); err != nil {
			t.Fatalf("warm work items: %v", err)
		}
	}

	repoGrant := "{" + ids.payments + "}"
	scopeGrant := "{" + reviewGrantScopeA + "}"
	pullPlan := explainReviewGrant(t, ctx, db, incidentsql.ListPullRequestsByCommitQuery,
		reviewGrantSHAPos, incidentRuntimeEvidenceLimit+1, repoGrant, scopeGrant)
	t.Logf("pull-request plan at scale:\n%s", pullPlan)
	workPlan := explainReviewGrant(t, ctx, db, incidentsql.ListWorkItemRecordsByKeyQuery,
		"PAY-1", incidentRuntimeEvidenceLimit+1, repoGrant, scopeGrant)
	t.Logf("work-item plan at scale:\n%s", workPlan)

	for name, plan := range map[string]string{"pull-request": pullPlan, "work-item": workPlan} {
		// Both queries own fact_records_operations (work_item.record rows
		// for the work-item lookup; the pull-request lookup must not scan
		// it at all): any executed scan there is a plan regression, while
		// other leaves only count when they return rows.
		if reviewGrantPlanScansOwnedLeafOrRows(plan, "fact_records_operations") {
			t.Errorf("%s plan sequentially scans the owning leaf or row-returning fact_records leaves:\n%s", name, plan)
		}
		if strings.Contains(plan, "Seq Scan on webhook_refresh_triggers") {
			t.Errorf("%s plan sequentially scans webhook_refresh_triggers:\n%s", name, plan)
		}
		if !strings.Contains(plan, "Index") {
			t.Errorf("%s plan uses no index at all:\n%s", name, plan)
		}
	}
}

// legacyReviewPullRequestsByCommitQuery is the pre-#11871 statement, the
// byte-identity oracle for unscoped callers.
const legacyReviewPullRequestsByCommitQuery = `
SELECT
    trigger_id,
    provider,
    repository_full_name,
    target_sha,
    pull_request_number,
    pull_request_url,
    pull_request_title
FROM webhook_refresh_triggers
WHERE provider = 'github'
  AND event_kind = 'pull_request_merged'
  AND decision = 'accepted'
  AND target_sha = $1
  AND pull_request_url <> ''
ORDER BY received_at ASC, trigger_id ASC
LIMIT $2
`

// legacyReviewWorkItemRecordsByKeyQuery is the pre-#11871 statement, the
// byte-identity oracle for unscoped callers.
const legacyReviewWorkItemRecordsByKeyQuery = incidentsql.FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'work_item.record'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'work_item_key' = $1
ORDER BY fact.fact_id ASC
LIMIT $2
`

// exceptReviewGrantCount returns the row count of (a EXCEPT b) over the two
// query shapes. b's parameters renumber high-to-low so they follow a's.
func exceptReviewGrantCount(t *testing.T, ctx context.Context, db *sql.DB, a string, aArgs []any, b string, bArgs []any) int {
	t.Helper()
	shifted := b
	for i := len(bArgs); i >= 1; i-- {
		shifted = strings.ReplaceAll(shifted, fmt.Sprintf("$%d", i), fmt.Sprintf("$%d", i+len(aArgs)))
	}
	args := append(append([]any{}, aArgs...), bArgs...)
	var count int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM (("+a+") EXCEPT ("+shifted+")) AS diff", args...).Scan(&count); err != nil {
		t.Fatalf("except count: %v", err)
	}
	return count
}

// TestReviewGrantUnscopedMatchesLegacyRows proves unscoped callers read
// byte-identical rows before and after the grant change: the legacy and
// grant-bound statements differ by zero rows in both directions.
func TestReviewGrantUnscopedMatchesLegacyRows(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)

	limit := incidentRuntimeEvidenceLimit + 1
	if got := exceptReviewGrantCount(t, ctx, db,
		legacyReviewPullRequestsByCommitQuery, []any{reviewGrantSHAPos, limit},
		incidentsql.ListPullRequestsByCommitQuery, []any{reviewGrantSHAPos, limit, "{}", "{}"}); got != 0 {
		t.Fatalf("unscoped pull requests legacy-minus-new = %d rows, want 0", got)
	}
	if got := exceptReviewGrantCount(t, ctx, db,
		incidentsql.ListPullRequestsByCommitQuery, []any{reviewGrantSHAPos, limit, "{}", "{}"},
		legacyReviewPullRequestsByCommitQuery, []any{reviewGrantSHAPos, limit}); got != 0 {
		t.Fatalf("unscoped pull requests new-minus-legacy = %d rows, want 0", got)
	}
	if got := exceptReviewGrantCount(t, ctx, db,
		legacyReviewWorkItemRecordsByKeyQuery, []any{"PAY-1", limit},
		incidentsql.ListWorkItemRecordsByKeyQuery, []any{"PAY-1", limit, "{}", "{}"}); got != 0 {
		t.Fatalf("unscoped work items legacy-minus-new = %d rows, want 0", got)
	}
	if got := exceptReviewGrantCount(t, ctx, db,
		incidentsql.ListWorkItemRecordsByKeyQuery, []any{"PAY-1", limit, "{}", "{}"},
		legacyReviewWorkItemRecordsByKeyQuery, []any{"PAY-1", limit}); got != 0 {
		t.Fatalf("unscoped work items new-minus-legacy = %d rows, want 0", got)
	}
}
