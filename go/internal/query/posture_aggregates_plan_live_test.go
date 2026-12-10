// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const postureAggregateScaleBudgetMs = 250.0

// TestPostureContainerImageIdentityRollupPlanAndParityLive proves migration
// 478 (materialized legacy_facts inside Arm 2 of
// container_image_identity_current_supports) and single-pass GROUPING SETS +
// first_value strength folding in CountContainerImageIdentities at 2,500-scope
// cardinality with explicit latency and buffer-reduction budgets.
func TestPostureContainerImageIdentityRollupPlanAndParityLive(t *testing.T) {
	ctx, db := openPostureDisposableDB(t)
	seedPostureDecoyScopes(t, ctx, db, "scope:decoy:", "gen:decoy:", 2500, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))

	// Seed 10 active image scopes holding 600 supports across 200 digests.
	seedPostureDecoyScopes(t, ctx, db, "scope:img:", "gen:img:", 10, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	mustExecPosture(t, ctx, db, `
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
SELECT sha256(convert_to('set:' || s, 'UTF8')), 'scope:img:' || s,
       sha256(convert_to('hash:' || s, 'UTF8')), 60
FROM generate_series(1, 10) AS s`)
	mustExecPosture(t, ctx, db, `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers, evidence_fact_ids
)
SELECT
    sha256(convert_to('set:' || (((d - 1) % 10) + 1), 'UTF8')),
    'sha256:' || lpad(to_hex(d), 64, '0'),
    sha256(convert_to('sup:' || d || ':' || k, 'UTF8')),
    'registry.example.com/app/img-' || d || '@sha256:' || lpad(to_hex(d), 64, '0'),
    'registry.example.com/app/img-' || d,
    CASE WHEN d % 4 = 0 THEN 'tag_resolved' ELSE 'exact_digest' END,
    CASE k
        WHEN 1 THEN 'tag_observation_with_digest'
        WHEN 2 THEN 'artifact_digest_with_registry_observation'
        ELSE 'explicit_digest'
    END,
    1,
    ARRAY['repository:repo-' || ((d % 20) + 1)]::text[],
    ARRAY['observed_resource']::text[],
    ARRAY['fact-' || d || '-' || k]::text[]
FROM generate_series(1, 200) AS d
CROSS JOIN generate_series(1, 3) AS k`)
	mustExecPosture(t, ctx, db, `
UPDATE container_image_identity_scope_state
SET active_set_id = sha256(convert_to('set:' || substring(scope_id FROM 11), 'UTF8')),
    last_set_id = sha256(convert_to('set:' || substring(scope_id FROM 11), 'UTF8')),
    last_set_hash = sha256(convert_to('hash:' || substring(scope_id FROM 11), 'UTF8')),
    source_system = 'git', collector_kind = 'git', source_confidence = 'inferred',
    source_fact_key = 'intent:scale', observed_at = clock_timestamp(), ingested_at = clock_timestamp()
WHERE scope_id LIKE 'scope:img:%'`)
	mustExecPosture(t, ctx, db, `VACUUM ANALYZE ingestion_scopes, scope_generations, container_image_identity_scope_state, container_image_identity_supports, fact_records`)

	aggregates := NewPostgresContainerImageIdentityAggregateStore(db)
	count, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(unscoped): %v", err)
	}
	if count.TotalIdentities != 200 || count.ByOutcome["exact_digest"] != 150 || count.ByOutcome["tag_resolved"] != 50 || count.ByIdentityStrength["explicit_digest"] != 200 {
		t.Fatalf("unscoped scale count = %+v, want total=200 exact=150 tag_resolved=50 explicit_digest=200", count)
	}
	scoped, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{
		AllowedSourceRepositoryIDs: []string{"repository:repo-1"},
	})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(scoped): %v", err)
	}
	if scoped.TotalIdentities != 10 || scoped.ByIdentityStrength["explicit_digest"] != 10 {
		t.Fatalf("scoped count = %+v, want total=10 explicit_digest=10", scoped)
	}
	emptyCount, err := aggregates.CountContainerImageIdentities(ctx, ContainerImageIdentityAggregateFilter{
		Digest: "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	})
	if err != nil {
		t.Fatalf("CountContainerImageIdentities(empty): %v", err)
	}
	if emptyCount.TotalIdentities != 0 || len(emptyCount.ByOutcome) != 0 || len(emptyCount.ByIdentityStrength) != 0 {
		t.Fatalf("empty count = %+v, want zero total and empty maps", emptyCount)
	}

	// Measure A/B: before (legacy 3-query self-join) vs after (single-pass
	// GROUPING SETS + first_value over migration 478 legacy_facts view).
	legacyImgQuery := `
WITH filtered_supports AS MATERIALIZED (
    SELECT support.* FROM container_image_identity_current_supports AS support
),
ranked_supports AS MATERIALIZED (
    SELECT support.digest, support.outcome,
           row_number() OVER (PARTITION BY digest ORDER BY repository_id, image_ref, scope_id, support_id) AS support_rank
    FROM filtered_supports AS support
),
identity_strengths AS MATERIALIZED (
    SELECT support.digest, support.identity_strength AS value
    FROM (
        SELECT support.digest, support.identity_strength, support.support_id,
               row_number() OVER (PARTITION BY support.digest ORDER BY support.identity_strength, support.support_id) AS strength_rank
        FROM filtered_supports AS support
    ) AS support WHERE support.strength_rank = 1
)
SELECT COALESCE(NULLIF(support.outcome, ''), 'unknown'), COUNT(*)
FROM ranked_supports AS support
JOIN identity_strengths AS strength USING (digest)
WHERE support.support_rank = 1
GROUP BY 1`
	var beforeMs float64
	var beforeBufs int
	for i := 0; i < 3; i++ {
		ms, bufs := parseExplainMetrics(t, explainPosturePlan(t, ctx, db, legacyImgQuery))
		beforeMs += ms
		beforeBufs += bufs
	}
	afterPlan := explainPosturePlan(t, ctx, db, containerImageIdentityAggregateRollupQuery, "", "", "", "", "", []string{})
	afterMs, afterBufs := parseExplainMetrics(t, afterPlan)
	t.Logf("container_image_identities 2,500-scope/600-support A/B: before(3x self-join)=%.3fms/%d bufs, after(1x first_value GROUPING SETS)=%.3fms/%d bufs\n%s", beforeMs, beforeBufs, afterMs, afterBufs, afterPlan)
	if !strings.Contains(afterPlan, "CTE legacy_facts") {
		t.Fatalf("expected materialized legacy_facts CTE in view plan, got:\n%s", afterPlan)
	}
	if strings.Contains(afterPlan, "identity_strengths") {
		t.Fatalf("rollup plan must not self-join identity_strengths, got:\n%s", afterPlan)
	}
	if afterMs > postureAggregateScaleBudgetMs {
		t.Fatalf("container image rollup execution %.3fms exceeded %.0fms budget", afterMs, postureAggregateScaleBudgetMs)
	}
	if afterBufs >= beforeBufs || afterBufs > 3000 {
		t.Fatalf("container image rollup buffers=%d failed reduction vs before=%d and <=3000 budget", afterBufs, beforeBufs)
	}
}

// TestPostureSecurityAlertReconciliationRollupPlanAndParityLive proves
// single-pass GROUPING SETS and candidate_facts materialization in
// alerts.PostgresAggregateStore.CountSecurityAlertReconciliations at
// 2,500-scope cardinality with explicit latency and buffer-reduction budgets.
func TestPostureSecurityAlertReconciliationRollupPlanAndParityLive(t *testing.T) {
	ctx, db := openPostureDisposableDB(t)
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)

	seedPostureDecoyScopes(t, ctx, db, "scope:alert-decoy:", "gen:alert-decoy:", 2500, t0)
	mustExecPosture(t, ctx, db, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, collector_kind, source_fact_key, payload, observed_at, ingested_at, is_tombstone
)
SELECT 'fact:other:' || g, 'scope:alert-decoy:' || g, 'gen:alert-decoy:' || g,
       'repository.metadata', 'fact:other:' || g, 'git', 'git', 'fact:other:' || g,
       '{}'::jsonb, $1, $1, FALSE
FROM generate_series(1, 2500) AS g`, t0)

	seedPostureDecoyScopes(t, ctx, db, "scope:alert:", "gen:alert:", 2, t0)
	mustExecPosture(t, ctx, db, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, collector_kind, source_fact_key, payload, observed_at, ingested_at, is_tombstone
)
SELECT
    'fact:alert:' || g || ':old', 'scope:alert:' || ((g % 2) + 1), 'gen:alert:' || ((g % 2) + 1),
    'reducer_security_alert_reconciliation', 'fact:alert:' || g || ':old',
    'reducer', 'reducer', 'fact:alert:' || g || ':old',
    jsonb_build_object(
        'provider', 'github_dependabot', 'provider_alert_id', 'alert-' || g,
        'repository_id', 'repository:repo-' || ((g % 2) + 1),
        'provider_repository_id', 'repository:repo-' || ((g % 2) + 1),
        'scope_id', 'scope:alert:' || ((g % 2) + 1),
        'package_id', 'npm://registry.npmjs.org/example',
        'cve_ids', jsonb_build_array('CVE-2026-0001'), 'ghsa_ids', jsonb_build_array('GHSA-0001'),
        'reconciliation_status', 'unmatched', 'provider_state', 'open', 'source_freshness', 'active'
    ), $1, $1, FALSE
FROM generate_series(1, 100) AS g`, t0)
	mustExecPosture(t, ctx, db, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, collector_kind, source_fact_key, payload, observed_at, ingested_at, is_tombstone
)
SELECT
    'fact:alert:' || g || ':new', 'scope:alert:' || ((g % 2) + 1), 'gen:alert:' || ((g % 2) + 1),
    'reducer_security_alert_reconciliation', 'fact:alert:' || g || ':new',
    'reducer', 'reducer', 'fact:alert:' || g || ':new',
    jsonb_build_object(
        'provider', 'github_dependabot', 'provider_alert_id', 'alert-' || g,
        'repository_id', 'repository:repo-' || ((g % 2) + 1),
        'provider_repository_id', 'repository:repo-' || ((g % 2) + 1),
        'scope_id', 'scope:alert:' || ((g % 2) + 1),
        'package_id', 'npm://registry.npmjs.org/example',
        'cve_ids', jsonb_build_array('CVE-2026-0001'), 'ghsa_ids', jsonb_build_array('GHSA-0001'),
        'reconciliation_status', CASE WHEN g % 2 = 0 THEN 'matched' ELSE 'stale' END,
        'provider_state', CASE WHEN g % 2 = 0 THEN 'open' ELSE 'fixed' END,
        'source_freshness', CASE WHEN g % 2 = 0 THEN 'active' ELSE 'partial' END
    ), $1, $1, FALSE
FROM generate_series(1, 100) AS g`, t1)
	mustExecPosture(t, ctx, db, `VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`)

	store := alerts.NewPostgresAggregateStore(db)
	got, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(unscoped): %v", err)
	}
	if got.TotalReconciliations != 100 || got.ByReconciliationStatus["matched"] != 50 || got.ByReconciliationStatus["stale"] != 50 || got.ByProvider["github_dependabot"] != 100 || got.ByProviderState["open"] != 50 || got.ByProviderState["fixed"] != 50 || got.BySourceFreshness["active"] != 50 || got.BySourceFreshness["partial"] != 50 {
		t.Fatalf("unscoped alert rollup = %+v", got)
	}
	scoped, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
		AllowedSourceRepositoryIDs: []string{"repository:repo-1"},
	})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(scoped): %v", err)
	}
	if scoped.TotalReconciliations != 50 || scoped.ByReconciliationStatus["matched"] != 50 || scoped.ByReconciliationStatus["stale"] != 0 {
		t.Fatalf("scoped alert rollup = %+v, want 50 matched for repository:repo-1", scoped)
	}
	empty, err := store.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
		Provider: "nonexistent_provider",
	})
	if err != nil {
		t.Fatalf("CountSecurityAlertReconciliations(empty): %v", err)
	}
	if empty.TotalReconciliations != 0 || len(empty.ByReconciliationStatus) != 0 || len(empty.ByProvider) != 0 || len(empty.ByProviderState) != 0 || len(empty.BySourceFreshness) != 0 {
		t.Fatalf("empty alert rollup = %+v, want zero total and empty maps", empty)
	}

	// Measure A/B: before (legacy unmaterialized 5-query count) vs after
	// (shipped alerts.AggregateRollupSQL with candidate_facts + GROUPING SETS).
	legacyAlertQuery := `
WITH security_alert_current AS (
  SELECT fact.payload,
         ROW_NUMBER() OVER (
           PARTITION BY COALESCE(NULLIF(fact.payload->>'provider', ''), 'unknown'),
                        COALESCE(NULLIF(fact.payload->>'provider_alert_id', ''), 'unknown'),
                        COALESCE(NULLIF(fact.payload->>'provider_repository_id', ''), 'unknown')
           ORDER BY fact.observed_at DESC, fact.ingested_at DESC, fact.fact_id DESC
         ) AS rn
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
  WHERE fact.fact_kind = 'reducer_security_alert_reconciliation' AND fact.is_tombstone = FALSE AND generation.status = 'active'
)
SELECT COUNT(*) FROM security_alert_current WHERE rn = 1`
	var beforeMs float64
	var beforeBufs int
	for i := 0; i < 5; i++ {
		ms, bufs := parseExplainMetrics(t, explainPosturePlan(t, ctx, db, legacyAlertQuery))
		beforeMs += ms
		beforeBufs += bufs
	}
	afterPlan := explainPosturePlan(t, ctx, db, alerts.AggregateRollupSQL, []string{}, "", "", "", "", "", "", []string{})
	afterMs, afterBufs := parseExplainMetrics(t, afterPlan)
	t.Logf("security_alert_reconciliations 2,500-scope A/B: before(5x unmaterialized)=%.3fms/%d bufs, after(1x candidate_facts GROUPING SETS)=%.3fms/%d bufs\n%s", beforeMs, beforeBufs, afterMs, afterBufs, afterPlan)
	if !strings.Contains(afterPlan, "CTE candidate_facts") {
		t.Fatalf("expected materialized candidate_facts CTE in alert rollup plan, got:\n%s", afterPlan)
	}
	if afterMs > postureAggregateScaleBudgetMs {
		t.Fatalf("alert rollup execution %.3fms exceeded %.0fms budget", afterMs, postureAggregateScaleBudgetMs)
	}
	if afterBufs >= beforeBufs || afterBufs > 1500 {
		t.Fatalf("alert rollup buffers=%d failed reduction vs before=%d and <=1500 budget", afterBufs, beforeBufs)
	}
}

// TestPostureImpactWinnersUnscopedCoveringIndexPlanAndBudgetLive proves
// migration 479 (supply_chain_impact_winners_rollup_cover_idx) and
// AggregateWinnersUnscopedCombinedCountQuery on 2,000 inline-JSONB winners
// rows with explicit Index Only Scan, Heap Fetches: 0, execution-time, and
// >2x buffer-reduction budgets.
func TestPostureImpactWinnersUnscopedCoveringIndexPlanAndBudgetLive(t *testing.T) {
	ctx, db := openPostureDisposableDB(t)
	readAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	mustExecPosture(t, ctx, db, `
INSERT INTO supply_chain_impact_canonical_winners (
    canonical_key, winner_fact_id, winner_scope_id, finding_id,
    priority_score, source_count, impact_status, ecosystem, severity_bucket,
    repository_id, cve_id, advisory_id, package_id, subject_digest, image_ref,
    priority_bucket, detection_profile, observed_version, match_reason,
    suppression_state, suppression_expires_at,
    service_ids, workload_ids, environments, materialized_at, payload, source_confidence
)
SELECT
    'posture-cover-' || g, 'fact-cover-' || g,
    CASE WHEN g % 40 = 0 THEN 'image://derived/scope-' || g ELSE 'git-repository-scope:repository:repo-' || (g % 25) END,
    'finding-cover-' || g, 50.0, 1,
    CASE WHEN g % 3 = 0 THEN 'affected_exact' WHEN g % 3 = 1 THEN 'possibly_affected' ELSE 'not_affected_known_fixed' END,
    'npm',
    CASE WHEN g % 4 = 0 THEN 'critical' WHEN g % 4 = 1 THEN 'high' WHEN g % 4 = 2 THEN 'medium' ELSE 'low' END,
    'repository:repo-' || (g % 25),
    'CVE-2026-' || lpad((g % 100)::text, 4, '0'),
    'GHSA-' || lpad((g % 100)::text, 4, '0'),
    'npm://registry.npmjs.org/pkg-' || (g % 40),
    '', '',
    CASE WHEN g % 3 = 0 THEN 'immediate' WHEN g % 3 = 1 THEN 'urgent' ELSE 'monitor' END,
    'comprehensive', '1.0.0', 'npm_semver_affected_range',
    CASE WHEN g % 25 = 0 THEN 'dismissed' WHEN g % 31 = 0 THEN 'accepted_risk' ELSE '' END,
    CASE WHEN g % 31 = 0 THEN $1::timestamptz - interval '1 hour' ELSE NULL END,
    '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, $1::timestamptz,
    jsonb_build_object('evidence', (SELECT jsonb_agg(encode(sha256(convert_to(g::text || ':' || k::text, 'UTF8')), 'hex')) FROM generate_series(1, 20) AS k), 'seq', g),
    'observed'
FROM generate_series(1, 2000) AS g`, readAt)
	mustExecPosture(t, ctx, db, `
INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at)
VALUES (1, 0, 1, $1)
ON CONFLICT (singleton, shard_id) DO UPDATE SET shard_count = 1, materialized_at = EXCLUDED.materialized_at`, readAt)
	mustExecPosture(t, ctx, db, `VACUUM ANALYZE supply_chain_impact_canonical_winners`)

	store := impact.NewPostgresAggregateStoreWithReadModel(db, true)
	store.Now = func() time.Time { return readAt }
	got, err := store.CountSupplyChainImpactFindings(ctx, impact.AggregateFilter{})
	if err != nil {
		t.Fatalf("CountSupplyChainImpactFindings(unscoped): %v", err)
	}
	if got.TotalFindings != 1950 || got.AffectedRepositories != 25 || got.AffectedPackages != 39 {
		t.Fatalf("unscoped winners count = %+v, want 1950 non-derived findings across 25 repos and 39 pkgs", got)
	}

	beforeArgs := []any{
		"", "", "", "", "", "", "", "", "", "", "", "", "", 0, "", false, "",
		[]string{},
		[]string{},
		readAt,
		false, "", "", "", "",
		[]string{},
		"", "",
	}
	beforePlan := explainPostureFullHeapBaseline(t, ctx, db, impact.AggregateWinnersCombinedCountQuery, beforeArgs...)
	afterPlan := explainPosturePlan(t, ctx, db, impact.AggregateWinnersUnscopedCombinedCountQuery, false, readAt)
	beforeMs, beforeBufs := parseExplainMetrics(t, beforePlan)
	afterMs, afterBufs := parseExplainMetrics(t, afterPlan)
	t.Logf("impact_winners 2,000-row A/B: before(full-heap)=%.3fms/%d bufs, after(covering-index)=%.3fms/%d bufs\n%s", beforeMs, beforeBufs, afterMs, afterBufs, afterPlan)
	if !strings.Contains(afterPlan, "Index Only Scan") || !strings.Contains(afterPlan, "supply_chain_impact_winners_rollup_cover_idx") {
		t.Fatalf("expected Index Only Scan on supply_chain_impact_winners_rollup_cover_idx, got:\n%s", afterPlan)
	}
	if !strings.Contains(afterPlan, "Heap Fetches: 0") {
		t.Fatalf("expected Heap Fetches: 0, got:\n%s", afterPlan)
	}
	if afterMs > postureAggregateScaleBudgetMs {
		t.Fatalf("unscoped winners covering-index execution %.3fms exceeded %.0fms budget", afterMs, postureAggregateScaleBudgetMs)
	}
	if afterBufs >= 250 || afterBufs*2 >= beforeBufs {
		t.Fatalf("unscoped winners buffers=%d (before=%d) failed <250 and >2x reduction budget", afterBufs, beforeBufs)
	}
}

func openPostureDisposableDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		2*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}
	return ctx, db
}

func seedPostureDecoyScopes(t *testing.T, ctx context.Context, db *sql.DB, scopePrefix, genPrefix string, count int, at time.Time) {
	t.Helper()
	mustExecPosture(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
)
SELECT $1 || g, 'repository', 'git', $1 || g, 'git', $1 || g, $3, $3, 'active', '{}'::jsonb
FROM generate_series(1, $2::int) AS g`, scopePrefix, count, at)
	mustExecPosture(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
)
SELECT $2 || g, $1 || g, 'snapshot', $4, $4, 'active', '{}'::jsonb
FROM generate_series(1, $3::int) AS g`, scopePrefix, genPrefix, count, at)
	mustExecPosture(t, ctx, db, `
UPDATE ingestion_scopes
SET active_generation_id = $2 || substring(scope_id FROM length($1) + 1)
WHERE scope_id LIKE $1 || '%'`, scopePrefix, genPrefix)
}

func mustExecPosture(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec posture fixture SQL: %v", err)
	}
}

func explainPosturePlan(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func explainPostureFullHeapBaseline(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only tx for full-heap baseline: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		"SET LOCAL enable_indexonlyscan = off",
		"SET LOCAL enable_indexscan = off",
		"SET LOCAL enable_bitmapscan = off",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN full-heap baseline: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func parseExplainMetrics(t *testing.T, plan string) (execMs float64, totalBufs int) {
	t.Helper()
	var foundExec, foundBuf bool
	for _, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Execution Time:") {
			if _, err := fmt.Sscanf(trimmed, "Execution Time: %f ms", &execMs); err == nil {
				foundExec = true
			}
		}
		if !foundBuf && strings.HasPrefix(trimmed, "Buffers: shared") {
			for _, field := range strings.Fields(trimmed) {
				var v int
				if _, err := fmt.Sscanf(field, "hit=%d", &v); err == nil {
					totalBufs += v
					foundBuf = true
				}
				if _, err := fmt.Sscanf(field, "read=%d", &v); err == nil {
					totalBufs += v
					foundBuf = true
				}
			}
		}
	}
	if !foundExec || !foundBuf {
		t.Fatalf("could not parse Execution Time / root Buffers from plan:\n%s", plan)
	}
	return execMs, totalBufs
}
