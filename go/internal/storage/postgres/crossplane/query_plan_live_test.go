// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// TestCrossplaneRedrivePagedClaimedReplayCostLive qualifies the real sweep
// across its default 500-target page boundary with stable claim ownership.
func testCrossplaneRedrivePagedClaimedReplayCostLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	now := time.Now().UTC()
	const (
		targets    = 501
		xrdScopeID = "scope-xrd-page-proof"
		group      = "database.example.com"
		kind       = "PostgreSQL"
	)
	intents := make([]runtime.ReducerIntent, 0, targets)
	for i := 0; i < targets; i++ {
		scopeID := fmt.Sprintf("scope-claim-page-%04d", i)
		generationID := fmt.Sprintf("gen-claim-page-%04d", i)
		seedCrossplaneRedriveClaimScope(ctx, t, db, scopeID, generationID, group, kind, 1, now)
		intents = append(intents, runtime.ReducerIntent{
			ScopeID: scopeID, GenerationID: generationID,
			Domain:    reducer.DomainCrossplaneSatisfiedByMaterialization,
			EntityKey: "crossplane_satisfied_by_materialization:" + scopeID,
			Reason:    "paged claimed replay proof", SourceSystem: "reducer",
		})
	}
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "page-proof-worker", 10*time.Minute)
	queue.ClaimDomain = reducer.DomainCrossplaneSatisfiedByMaterialization
	if _, err := queue.Enqueue(ctx, intents); err != nil {
		t.Fatalf("enqueue target work: %v", err)
	}
	claimed, err := queue.ClaimBatch(ctx, targets)
	if err != nil || len(claimed) != targets {
		t.Fatalf("claim target work = (%d, %v), want %d", len(claimed), err, targets)
	}
	sweeper := crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       statusstore.SQLQueryer{DB: db},
		State:    crossplanestore.NewCrossplaneRedriveStateStore(postgres.SQLDB{DB: db}),
		Replayer: queue, Owner: "page-proof-projector",
	}
	for generation := 1; generation <= 3; generation++ {
		if generation > 1 {
			if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET cross_scope_replay_required = FALSE WHERE stage = 'reducer' AND domain = 'crossplane_satisfied_by_materialization'`); err != nil {
				t.Fatalf("reset replay debt: %v", err)
			}
		}
		generationID := fmt.Sprintf("gen-xrd-page-%03d", generation)
		seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, generationID, group, kind, now.Add(time.Duration(generation)*time.Minute))
		sweepCtx, stop := context.WithTimeout(ctx, time.Minute)
		started := time.Now()
		result, err := sweeper.Sweep(sweepCtx, xrdScopeID, generationID)
		elapsed := time.Since(started)
		stop()
		if err != nil || result.Outcome != crossplanestore.CrossplaneRedriveOutcomeCompletedForTest || result.TargetsEnqueued != targets || result.PagesProcessed != 2 || elapsed >= time.Minute {
			t.Fatalf("sweep %d = (%+v, %v, %s), want completed/501 targets/2 pages/<60s", generation, result, err, elapsed)
		}
		var count, debt, claimedOwner int
		if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE cross_scope_replay_required), count(*) FILTER (WHERE status = 'claimed' AND lease_owner = 'page-proof-worker') FROM fact_work_items WHERE stage = 'reducer' AND domain = 'crossplane_satisfied_by_materialization'`).Scan(&count, &debt, &claimedOwner); err != nil {
			t.Fatalf("inspect sweep %d target work: %v", generation, err)
		}
		if count != targets || debt != targets || claimedOwner != targets {
			t.Fatalf("sweep %d target rows/debt/claimed owners = %d/%d/%d, want %d each", generation, count, debt, claimedOwner, targets)
		}
		t.Logf("generation=%d targets=%d pages=%d elapsed=%s replay_debt=%d claimed_owners=%d", generation, result.TargetsEnqueued, result.PagesProcessed, elapsed, debt, claimedOwner)
	}
}

// TestCrossplaneRedriveTargetDiscoveryQueryPlanLive is the committed
// theory-proof for issue #5476's partial index
// (fact_records_active_k8s_claim_redrive_idx): it seeds a representative
// worst-case corpus (many scopes, many K8sResource claim facts, a small
// minority matching the XRD's (group, kind)) and proves the target-discovery
// query is index-backed and bounded, never a full fact_records scan, without
// changing the answer.
//
// The OLD (no usable index) shape is reproduced by disabling index and
// bitmap scans for the SAME query on the SAME data within a rolled-back
// transaction -- the standard, non-destructive way to compare plans with and
// without an index present on a schema other tests may share, rather than
// dropping and recreating the real index. See the PR body for the full
// EXPLAIN (ANALYZE, BUFFERS) text this test's t.Logf output reproduces.
// TestCrossplaneRedriveTargetDiscoveryQueryPlanLive keeps every redrive scenario in the scheduled proof.
func TestCrossplaneRedriveTargetDiscoveryQueryPlanLive(t *testing.T) {
	t.Run("target_discovery_plan", testCrossplaneRedriveTargetDiscoveryQueryPlanLive)
	t.Run("paged_claimed_replay", testCrossplaneRedrivePagedClaimedReplayCostLive)
}

func testCrossplaneRedriveTargetDiscoveryQueryPlanLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `SET synchronous_commit = off`); err != nil {
		t.Fatalf("relax synchronous_commit: %v", err)
	}

	now := time.Now().UTC()
	const (
		numScopes      = 4000
		claimsPerScope = 50
		matchingScopes = 60 // ~1.5% match the XRD's (group, kind) -- the minority a real corpus expects
		xrdScopeID     = "scope-xrd-platform"
		xrdGenID       = "gen-xrd-platform-001"
		matchGroup     = "example.org"
		matchKind      = "XExampleClaim"
	)

	seedCrossplaneRedriveXRD(ctx, t, conn, xrdScopeID, xrdGenID, matchGroup, matchKind, now)
	for i := 0; i < numScopes; i++ {
		group, kind := matchGroup, matchKind
		if i >= matchingScopes {
			group = fmt.Sprintf("noise-%d.example.org", i%997)
			kind = fmt.Sprintf("NoiseKind%d", i%53)
		}
		seedCrossplaneRedriveClaimScope(ctx, t, conn, fmt.Sprintf("scope-claim-%05d", i), fmt.Sprintf("gen-claim-%05d-001", i), group, kind, claimsPerScope, now)
	}
	if _, err := conn.ExecContext(ctx, `ANALYZE fact_records; ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_work_items;`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	explain := func(label string, disableIndex bool) string {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if disableIndex {
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_indexscan = off`); err != nil {
				t.Fatalf("disable indexscan: %v", err)
			}
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
				t.Fatalf("disable bitmapscan: %v", err)
			}
		}
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+crossplanestore.ListCrossplaneRedriveTargetScopesQuery,
			matchGroup, matchKind, xrdScopeID, "", 500)
		if err != nil {
			t.Fatalf("%s: explain query: %v", label, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if scanErr := rows.Scan(&line); scanErr != nil {
				_ = rows.Close()
				t.Fatalf("scan explain line: %v", scanErr)
			}
			plan.WriteString(line)
			plan.WriteString("\n")
		}
		_ = rows.Close()
		t.Logf("=== %s ===\n%s", label, plan.String())
		return plan.String()
	}

	oldPlan := explain("OLD (indexscan/bitmapscan disabled -- pre-#5476 shape)", true)
	if !strings.Contains(oldPlan, "Seq Scan on fact_records") {
		t.Fatalf("expected OLD plan to fall back to a sequential scan of fact_records:\n%s", oldPlan)
	}

	newPlan := explain("NEW (fact_records_active_k8s_claim_redrive_idx)", false)
	if !strings.Contains(newPlan, "fact_records_active_k8s_claim_redrive_idx") {
		t.Fatalf("expected NEW plan to use fact_records_active_k8s_claim_redrive_idx:\n%s", newPlan)
	}
	// Post-522 the fixture's content_entity rows live on fact_records_code
	// only; the query carries no domain_family predicate, so the planner
	// still probes the other (empty) leaves with ~1us zero-row sequential
	// scans. The contract is that the populated leaf is index-served.
	if strings.Contains(newPlan, "Seq Scan on fact_records_code") {
		t.Fatalf("expected NEW plan to avoid a sequential scan of the populated fact_records_code leaf:\n%s", newPlan)
	}

	// Row-set equivalence: the indexed query must return EXACTLY the same
	// target scopes as the naive (index-disabled) shape -- the index may only
	// change the plan, never the answer.
	naive := collectCrossplaneRedriveTargetScopes(ctx, t, conn, true, matchGroup, matchKind, xrdScopeID)
	indexed := collectCrossplaneRedriveTargetScopes(ctx, t, conn, false, matchGroup, matchKind, xrdScopeID)
	onlyInNaive, onlyInIndexed := crossplaneRedriveSymmetricDiff(naive, indexed)
	t.Logf("naive=%d indexed=%d symmetric_diff_naive_only=%d symmetric_diff_indexed_only=%d",
		len(naive), len(indexed), len(onlyInNaive), len(onlyInIndexed))
	if len(onlyInNaive) != 0 || len(onlyInIndexed) != 0 {
		t.Fatalf("row-set mismatch between naive and indexed plans: naive_only=%v indexed_only=%v", onlyInNaive, onlyInIndexed)
	}
	if len(indexed) != matchingScopes {
		t.Fatalf("expected %d matching target scopes, got %d", matchingScopes, len(indexed))
	}

	// #10094: the same corpus with half its claim scopes delta-active.
	testCrossplaneRedriveDeltaBasePlanLive(ctx, t, db, conn, matchGroup, matchKind, xrdScopeID)
}

// crossplaneRedriveExecer is the minimal write surface the seed helpers need.
// Both *sql.Conn (a single checked-out connection, needed by the query-plan
// proof so EXPLAIN and the seed data share one session/planner cache) and
// *sql.DB (needed by the behavior proof, which must NOT hold a connection
// checked out while the handler/sweeper under test also draw from the same
// pool) satisfy it.
type crossplaneRedriveExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func seedCrossplaneRedriveXRD(ctx context.Context, t *testing.T, conn crossplaneRedriveExecer, scopeID, generationID, group, claimKind string, now time.Time) {
	t.Helper()
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1,'repository','git',$1,'git','p1',$2,$2,'active',$3,'{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id
	`, scopeID, now, generationID)
	// Supersede any PRIOR 'active' generation for this scope before
	// activating a new one: scope_generations_active_scope_idx is a unique
	// partial index on (scope_id) WHERE status = 'active', so a scope
	// activating a SECOND generation (e.g. a repeat-sync test) without first
	// retiring the old 'active' row would violate that constraint -- exactly
	// what a real resync's Ack does via supersedeProjectorActiveGenerationQuery.
	crossplaneRedriveMustExec(ctx, t, conn, `
		UPDATE scope_generations
		SET status = 'superseded'
		WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'
	`, scopeID, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1,$2,'sync',$3,$3,'active',$3,'{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING
	`, generationID, scopeID, now)
	// fact_id is keyed by (scopeID, generationID), not a hardcoded literal:
	// a hardcoded fact_id would silently no-op (ON CONFLICT DO NOTHING) when
	// the SAME xrd scope activates a SECOND generation (e.g. a repeat sync
	// test), since fact_records.fact_id is a global primary key.
	factID := "fact-xrd-" + generationID
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1,$2,$3,'content_entity',fact_domain_family('content_entity'),$1,'git',$1,$4,$4,FALSE,jsonb_build_object('entity_type','CrossplaneXRD','entity_id',$1 || '-uid','entity_metadata', jsonb_build_object('group', $5::text, 'claim_kind', $6::text)))
		ON CONFLICT (domain_family, fact_id) DO NOTHING
	`, factID, scopeID, generationID, now, group, claimKind)
}

func seedCrossplaneRedriveClaimScope(ctx context.Context, t *testing.T, conn crossplaneRedriveExecer, scopeID, generationID, group, kind string, claimsPerScope int, now time.Time) {
	t.Helper()
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1,'repository','git',$1,'git','p1',$2,$2,'active',$3,'{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id
	`, scopeID, now, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1,$2,'sync',$3,$3,'active',$3,'{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING
	`, generationID, scopeID, now)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
		    $1 || '-' || d::text, $2, $3, 'content_entity', fact_domain_family('content_entity'), $1 || '-' || d::text, 'git', $1 || '-' || d::text, $4, $4, FALSE,
		    jsonb_build_object('entity_type','K8sResource','entity_id', $1 || '-uid-' || d::text, 'entity_metadata', jsonb_build_object('api_version', $5::text || '/v1', 'kind', $6::text))
		FROM generate_series(0, $7::int-1) AS d
		ON CONFLICT (domain_family, fact_id) DO NOTHING
	`, scopeID, scopeID, generationID, now, group, kind, claimsPerScope)
}

func collectCrossplaneRedriveTargetScopes(
	ctx context.Context, t *testing.T, conn *sql.Conn, disableIndex bool,
	group, kind, xrdScopeID string,
) map[string]struct{} {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if disableIndex {
		if _, err := tx.ExecContext(ctx, `SET LOCAL enable_indexscan = off`); err != nil {
			t.Fatalf("disable indexscan: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
			t.Fatalf("disable bitmapscan: %v", err)
		}
	}
	out := make(map[string]struct{})
	after := ""
	const pageSize = 500
	for {
		rows, err := tx.QueryContext(ctx, crossplanestore.ListCrossplaneRedriveTargetScopesQuery, group, kind, xrdScopeID, after, pageSize)
		if err != nil {
			t.Fatalf("query target scopes: %v", err)
		}
		count := 0
		var last string
		for rows.Next() {
			var scopeID, genID string
			if scanErr := rows.Scan(&scopeID, &genID); scanErr != nil {
				_ = rows.Close()
				t.Fatalf("scan target scope: %v", scanErr)
			}
			out[scopeID] = struct{}{}
			last = scopeID
			count++
		}
		_ = rows.Close()
		if count < pageSize {
			break
		}
		after = last
	}
	return out
}

func crossplaneRedriveSymmetricDiff(a, b map[string]struct{}) (onlyA, onlyB []string) {
	for k := range a {
		if _, ok := b[k]; !ok {
			onlyA = append(onlyA, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			onlyB = append(onlyB, k)
		}
	}
	return onlyA, onlyB
}

func crossplaneRedriveMustExec(ctx context.Context, t *testing.T, conn crossplaneRedriveExecer, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// TestCrossplaneCompositionRedriveTargetDiscoveryQueryPlanLive proves
// ListCrossplaneCompositionRedriveTargetScopesQuery stays index-backed on
// crossplane_composition_targets_pkey under both force_custom_plan and
// force_generic_plan across >= 4,000 scopes (~1.5% matching), with zero
// Seq Scan, zero Sort, zero fact_records scan, and exact row-set equivalence
// (0/0 symmetric diff) against an index-disabled scan.
func TestCrossplaneCompositionRedriveTargetDiscoveryQueryPlanLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `SET synchronous_commit = off`); err != nil {
		t.Fatalf("relax synchronous_commit: %v", err)
	}

	now := time.Now().UTC()
	const (
		numScopes            = 4000
		matchingUnconfirmed  = 60 // 1.5% matching unconfirmed/stale targets
		matchingConfirmed    = 10 // already confirmed against activatingXRDUID (must be filtered out)
		xrdScopeID           = "scope-xrd-comp-plan"
		matchGroup           = "database.example.org"
		matchKind            = "XPostgreSQL"
		activatingXRDUID     = "xrd:pg-v2"
		staleConfirmedXRDUID = "xrd:pg-v1"
	)

	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		SELECT
			'scope-comp-plan-' || lpad(d::text, 5, '0'),
			'repository', 'git',
			'scope-comp-plan-' || lpad(d::text, 5, '0'),
			'git', 'p1', $1, $1, 'active',
			'gen-comp-plan-' || lpad(d::text, 5, '0'),
			'{}'::jsonb
		FROM generate_series(0, $2::int - 1) AS d
	`, now, numScopes)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		SELECT
			'gen-comp-plan-' || lpad(d::text, 5, '0'),
			'scope-comp-plan-' || lpad(d::text, 5, '0'),
			'sync', $1, $1, 'active', $1, '{}'::jsonb
		FROM generate_series(0, $2::int - 1) AS d
	`, now, numScopes)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO crossplane_composition_targets (scope_id, generation_id, composite_group, composite_kind, confirmed_xrd_uid, updated_at)
		SELECT
			'scope-comp-plan-' || lpad(d::text, 5, '0'),
			'gen-comp-plan-' || lpad(d::text, 5, '0'),
			CASE WHEN d < $3 THEN $4 ELSE 'noise-' || (d % 997)::text || '.example.org' END,
			CASE WHEN d < $3 THEN $5 ELSE 'XNoise' || (d % 53)::text END,
			CASE
				WHEN d < ($6 / 2) THEN ''
				WHEN d < $6 THEN $7
				WHEN d < $3 THEN $8
				ELSE ''
			END,
			$1
		FROM generate_series(0, $2::int - 1) AS d
	`, now, numScopes, matchingUnconfirmed+matchingConfirmed, matchGroup, matchKind, matchingUnconfirmed, staleConfirmedXRDUID, activatingXRDUID)

	if _, err := conn.ExecContext(ctx, `ANALYZE crossplane_composition_targets; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	const stmtName = "crossplane_comp_redrive_plan_stmt"
	if _, err := conn.ExecContext(ctx,
		"PREPARE "+stmtName+" (text, text, text, text, int, text) AS "+crossplanestore.ListCrossplaneCompositionRedriveTargetScopesQuery,
	); err != nil {
		t.Fatalf("prepare plan statement: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
	}()

	explainMode := func(label, planCacheMode string, disableIndex bool) string {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if planCacheMode != "" {
			if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode = `+planCacheMode); err != nil {
				t.Fatalf("set plan_cache_mode=%s: %v", planCacheMode, err)
			}
		}
		if disableIndex {
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_indexscan = off`); err != nil {
				t.Fatalf("disable indexscan: %v", err)
			}
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
				t.Fatalf("disable bitmapscan: %v", err)
			}
		}
		rows, err := tx.QueryContext(ctx,
			fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s ('%s', '%s', '%s', '', 500, '%s')",
				stmtName, matchGroup, matchKind, xrdScopeID, activatingXRDUID),
		)
		if err != nil {
			t.Fatalf("%s: explain execute: %v", label, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if scanErr := rows.Scan(&line); scanErr != nil {
				_ = rows.Close()
				t.Fatalf("scan explain line: %v", scanErr)
			}
			plan.WriteString(line)
			plan.WriteString("\n")
		}
		_ = rows.Close()
		t.Logf("=== %s ===\n%s", label, plan.String())
		return plan.String()
	}

	assertIndexPlan := func(label, plan string) {
		t.Helper()
		if !strings.Contains(plan, "Index Scan") || !strings.Contains(plan, "crossplane_composition_targets_pkey") {
			t.Fatalf("%s: expected Index Scan on crossplane_composition_targets_pkey:\n%s", label, plan)
		}
		if strings.Contains(plan, "Seq Scan") {
			t.Fatalf("%s: unexpected Seq Scan:\n%s", label, plan)
		}
		if strings.Contains(plan, "Sort") {
			t.Fatalf("%s: unexpected Sort:\n%s", label, plan)
		}
		if strings.Contains(plan, "fact_records") {
			t.Fatalf("%s: unexpected fact_records scan:\n%s", label, plan)
		}
	}

	customPlan := explainMode("COMPOSITION REDRIVE (force_custom_plan)", "force_custom_plan", false)
	assertIndexPlan("force_custom_plan", customPlan)

	genericPlan := explainMode("COMPOSITION REDRIVE (force_generic_plan)", "force_generic_plan", false)
	assertIndexPlan("force_generic_plan", genericPlan)

	_ = explainMode("COMPOSITION REDRIVE (indexscan/bitmapscan disabled)", "force_custom_plan", true)

	collect := func(disableIndex bool) map[string]struct{} {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin collect tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if disableIndex {
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_indexscan = off`); err != nil {
				t.Fatalf("disable indexscan: %v", err)
			}
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
				t.Fatalf("disable bitmapscan: %v", err)
			}
		}
		out := make(map[string]struct{})
		after := ""
		const pageSize = 25
		for {
			rows, err := tx.QueryContext(ctx,
				crossplanestore.ListCrossplaneCompositionRedriveTargetScopesQuery,
				matchGroup, matchKind, xrdScopeID, after, pageSize, activatingXRDUID,
			)
			if err != nil {
				t.Fatalf("query composition targets: %v", err)
			}
			count := 0
			var last string
			for rows.Next() {
				var scopeID, genID string
				if scanErr := rows.Scan(&scopeID, &genID); scanErr != nil {
					_ = rows.Close()
					t.Fatalf("scan composition target: %v", scanErr)
				}
				out[scopeID+"@"+genID] = struct{}{}
				last = scopeID
				count++
			}
			_ = rows.Close()
			if count < pageSize {
				break
			}
			after = last
		}
		return out
	}

	naive := collect(true)
	indexed := collect(false)
	onlyNaive, onlyIndexed := crossplaneRedriveSymmetricDiff(naive, indexed)
	t.Logf("composition_redrive naive=%d indexed=%d symmetric_diff_naive_only=%d symmetric_diff_indexed_only=%d",
		len(naive), len(indexed), len(onlyNaive), len(onlyIndexed))
	if len(onlyNaive) != 0 || len(onlyIndexed) != 0 {
		t.Fatalf("row-set mismatch: naive_only=%v indexed_only=%v", onlyNaive, onlyIndexed)
	}
	if len(indexed) != matchingUnconfirmed {
		t.Fatalf("expected %d matching unconfirmed scopes, got %d", matchingUnconfirmed, len(indexed))
	}
}
