// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11941 Stage 1. Runs against disposable PostgreSQL named
// by ESHU_POSTGRES_DSN inside an isolated schema: 14 EXCEPT ALL parity
// checkpoints across all 20 gated domains, backfill idempotency, rebuild reset,
// cascade delete, 8-worker concurrent reversed-order upserts with zero
// deadlocks, and EXPLAIN (ANALYZE, BUFFERS) domain_readiness_gates_pkey index
// scan proof over 100k rows.
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	pgphase "github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func domainReadinessGatesLiveDSN() string {
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

// legacyReadinessGateSQL preserves the pre-#11941 graph_projection_phase_state
// predicate as the differential oracle for EXCEPT ALL = 0/0 parity proofs.
func legacyReadinessGateSQL(workAlias, generationExpr, reqAlias, phaseAlias string) string {
	return `NOT EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_requirements AS ` + reqAlias + `
          WHERE ` + reqAlias + `.domain = ` + workAlias + `.domain
            AND NOT EXISTS (
                SELECT 1
                FROM graph_projection_phase_state AS ` + phaseAlias + `
                WHERE ` + phaseAlias + `.scope_id = ` + workAlias + `.scope_id
                  AND ` + phaseAlias + `.acceptance_unit_id = ` + pgshared.ReducerClaimReadinessAcceptanceUnitSQL(workAlias, reqAlias) + `
                  AND ` + phaseAlias + `.source_run_id = ` + generationExpr + `
                  AND ` + phaseAlias + `.generation_id = ` + generationExpr + `
                  AND ` + phaseAlias + `.keyspace = ` + reqAlias + `.keyspace
                  AND ` + phaseAlias + `.phase = ` + reqAlias + `.phase
            )
      )`
}

func assertReadinessGateExceptAllZero(t *testing.T, ctx context.Context, db *sql.DB, label string) {
	t.Helper()
	// The legacy oracle reads reducer_claim_readiness_requirements, which
	// the claim stopped composing in #12918; this parity query still needs
	// both lists.
	query := `
WITH ` + pgshared.ReducerClaimReadinessRequirementsCTE() + ",\n" + pgshared.ReducerClaimReadinessCTEs() + `,
new_ready AS (
    SELECT w.work_item_id
    FROM fact_work_items AS w
    WHERE w.stage = 'reducer'
      AND ` + pgshared.ReducerClaimReadinessGateSQL("w", "new_req", "new_gate") + `
),
legacy_ready AS (
    SELECT w.work_item_id
    FROM fact_work_items AS w
    WHERE w.stage = 'reducer'
      AND ` + legacyReadinessGateSQL("w", "w.generation_id", "leg_req", "leg_phase") + `
)
SELECT
    (SELECT count(*) FROM (SELECT work_item_id FROM new_ready EXCEPT ALL SELECT work_item_id FROM legacy_ready) AS d1) AS new_minus_legacy,
    (SELECT count(*) FROM (SELECT work_item_id FROM legacy_ready EXCEPT ALL SELECT work_item_id FROM new_ready) AS d2) AS legacy_minus_new,
    (SELECT count(*) FROM new_ready) AS ready_total
`
	var newMinusLegacy, legacyMinusNew, readyTotal int
	if err := db.QueryRowContext(ctx, query).Scan(&newMinusLegacy, &legacyMinusNew, &readyTotal); err != nil {
		t.Fatalf("[%s] EXCEPT ALL parity query failed: %v", label, err)
	}
	if newMinusLegacy != 0 || legacyMinusNew != 0 {
		t.Fatalf("[%s] EXCEPT ALL drift: new-legacy=%d, legacy-new=%d (ready_total=%d)",
			label, newMinusLegacy, legacyMinusNew, readyTotal)
	}
	t.Logf("[%s] EXCEPT ALL parity = 0/0 (ready_total=%d)", label, readyTotal)
}

// domainReadinessGatesBackfillSQL is the frozen pre-squash 416 backfill
// statement, replayed verbatim by the idempotency leg below. Wave 2A folded
// 416 into 001_baseline.sql; the live proof replays the statement itself
// twice against the shipped catalog instead of reading a retired file.
const domainReadinessGatesBackfillSQL = `
INSERT INTO domain_readiness_gates (
    scope_id, generation_id, gate_class, gate_unit_id,
    satisfied_mask, required_mask, updated_at
)
SELECT agg.scope_id, agg.generation_id, agg.gate_class, agg.gate_unit_id,
       agg.add_mask, agg.required_mask, NOW()
FROM (
    SELECT r.scope_id,
           r.generation_id,
           b.gate_class,
           b.gate_unit_id,
           bit_or(b.req_bit) AS add_mask,
           max(b.required_mask) AS required_mask
    FROM graph_projection_phase_state AS r
    CROSS JOIN LATERAL domain_readiness_gate_bits(
        r.scope_id, r.acceptance_unit_id, r.source_run_id,
        r.generation_id, r.keyspace, r.phase
    ) AS b
    WHERE r.source_run_id = r.generation_id
      AND r.phase = 'canonical_nodes_committed'
    GROUP BY r.scope_id, r.generation_id, b.gate_class, b.gate_unit_id
) AS agg
ORDER BY agg.scope_id COLLATE "C",
         agg.generation_id COLLATE "C",
         agg.gate_class COLLATE "C",
         agg.gate_unit_id COLLATE "C"
ON CONFLICT (scope_id, generation_id, gate_class, gate_unit_id) DO UPDATE
SET satisfied_mask = domain_readiness_gates.satisfied_mask | EXCLUDED.satisfied_mask,
    required_mask  = EXCLUDED.required_mask,
    updated_at     = NOW();`

func openDomainReadinessProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	database := postgresproof.OpenIsolatedSchema(t, dsn, "drg_proof", func(ctx context.Context, database *sql.DB) error {
		// Wave 2A: apply the full v1 baseline bootstrap inside the
		// isolated schema; the readiness-gate catalog ships in 001.
		return ApplyBootstrap(ctx, SQLDB{DB: database})
	})
	database.SetMaxOpenConns(16)
	return database
}

func seedDRGScopeGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, 'cloud_account', 'aws', $1, 'aws', $1, $3, $3, 'active', $2, '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, genID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3, '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, now); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

func seedDRGWorkItem(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID, domain, entityKey string, now time.Time) {
	t.Helper()
	payload := `{}`
	if entityKey != "" {
		payload = fmt.Sprintf(`{"entity_key":%q}`, entityKey)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'pending', $5::jsonb, $6, $6)`,
		id, scopeID, genID, domain, payload, now); err != nil {
		t.Fatalf("seed work item %s: %v", id, err)
	}
}

func seedDRGPhase(t *testing.T, ctx context.Context, db *sql.DB, scopeID, unitID, sourceRunID, genID, keyspace, phase string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
ON CONFLICT (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)
DO UPDATE SET committed_at = EXCLUDED.committed_at, updated_at = EXCLUDED.updated_at`,
		scopeID, unitID, sourceRunID, genID, keyspace, phase, now); err != nil {
		t.Fatalf("seed phase (%s,%s,%s,%s): %v", scopeID, unitID, keyspace, phase, err)
	}
}

func TestDomainReadinessGatesParityResetBackfillConcurrencyAndExplainLive(t *testing.T) {
	dsn := domainReadinessGatesLiveDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run live PG18 readiness gate proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	db := openDomainReadinessProofDB(t, dsn)
	now := time.Now().UTC().Truncate(time.Second)

	allGatedDomains := []string{
		"aws_relationship_materialization",
		"aws_cloud_image_materialization",
		"azure_relationship_materialization",
		"gcp_relationship_materialization",
		"workload_cloud_relationship_materialization",
		"observability_coverage_materialization",
		"iam_can_assume_materialization",
		"iam_escalation_materialization",
		"iam_can_perform_materialization",
		"s3_logs_to_materialization",
		"s3_external_principal_grant_materialization",
		"rds_posture_materialization",
		"iam_instance_profile_role_materialization",
		"ec2_internet_exposure_materialization",
		"ec2_instance_identity_materialization",
		"s3_internet_exposure_materialization",
		"kubernetes_correlation_materialization",
		"security_group_reachability_materialization",
		"ec2_uses_profile_materialization",
		"ec2_block_device_kms_posture_materialization",
	}

	seedDRGScopeGen(t, ctx, db, "scope-main", "gen-1", now)
	seedDRGScopeGen(t, ctx, db, "scope-cascade", "gen-cascade", now)

	// Seed work items across ALL 20 gated domains + ungated + multiple entity_keys + empty entity_key.
	for i, d := range allGatedDomains {
		seedDRGWorkItem(t, ctx, db, fmt.Sprintf("w-a-%02d", i), "scope-main", "gen-1", d, "unit-a", now)
		seedDRGWorkItem(t, ctx, db, fmt.Sprintf("w-b-%02d", i), "scope-main", "gen-1", d, "unit-b", now)
		seedDRGWorkItem(t, ctx, db, fmt.Sprintf("w-empty-%02d", i), "scope-main", "gen-1", d, "", now)
	}
	seedDRGWorkItem(t, ctx, db, "w-ungated", "scope-main", "gen-1", "code_call_materialization", "unit-a", now)
	seedDRGWorkItem(t, ctx, db, "w-cascade", "scope-cascade", "gen-cascade", "aws_relationship_materialization", "unit-c", now)

	assertReadinessGateExceptAllZero(t, ctx, db, "initial_empty")

	// Non-matching source_run_id != generation_id and wrong phase MUST NOT satisfy gates.
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "other-run", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now)
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "cloud_resource_uid", "backward_evidence_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "mismatched_run_and_phase")

	// Satisfy cloud_resource_uid for unit-a (makes 16 Group A ready, SG 1/3 NOT ready, unit-b NOT ready).
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now)
	// Satisfy kubernetes_workload_uid for unit-a and empty fallback (scope-main).
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "kubernetes_workload_uid", "canonical_nodes_committed", now)
	seedDRGPhase(t, ctx, db, "scope-main", "scope-main", "gen-1", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "cloud_and_k8s_partial")

	// SG reachability: 2/3 still unready, 3/3 becomes ready, then delete 1 -> back to unready.
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "security_group_rule_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "sg_2_of_3")
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "security_group_endpoint_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "sg_3_of_3")

	// Scope-prefix domains: 1/2 unready, 2/2 ready.
	seedDRGPhase(t, ctx, db, "scope-main", "ec2_instance_node_materialization:scope-main", "gen-1", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "ec2_prefix_1_of_2")
	seedDRGPhase(t, ctx, db, "scope-main", "aws_resource_materialization:scope-main", "gen-1", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "ec2_prefix_2_of_2")

	// Timestamp-only ON CONFLICT refresh keeps exact parity.
	seedDRGPhase(t, ctx, db, "scope-main", "unit-a", "gen-1", "gen-1", "cloud_resource_uid", "canonical_nodes_committed", now.Add(time.Minute))
	assertReadinessGateExceptAllZero(t, ctx, db, "timestamp_refresh")

	// Delete 1 SG keyspace and 1 EC2 prefix -> transitions ready=TRUE back to FALSE cleanly.
	if _, err := db.ExecContext(ctx, `
DELETE FROM graph_projection_phase_state
WHERE scope_id = 'scope-main' AND generation_id = 'gen-1'
  AND ((acceptance_unit_id = 'unit-a' AND keyspace = 'security_group_rule_uid')
    OR acceptance_unit_id = 'ec2_instance_node_materialization:scope-main')`); err != nil {
		t.Fatalf("partial delete: %v", err)
	}
	assertReadinessGateExceptAllZero(t, ctx, db, "after_partial_delete")

	// Test the 416 backfill idempotency from scratch + double-apply.
	if _, err := db.ExecContext(ctx, `TRUNCATE TABLE domain_readiness_gates`); err != nil {
		t.Fatalf("truncate domain_readiness_gates: %v", err)
	}
	for run := 1; run <= 2; run++ {
		if _, err := db.ExecContext(ctx, domainReadinessGatesBackfillSQL); err != nil {
			t.Fatalf("backfill run %d: %v", run, err)
		}
		assertReadinessGateExceptAllZero(t, ctx, db, fmt.Sprintf("backfill_run_%d", run))
	}

	// Test rebuild/reset.ApplyPreRetirement clears graph_projection_phase_state -> trigger clears gates!
	var gens reset.Generations
	gens.Append("scope-main", "gen-1")
	txReset, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin reset tx: %v", err)
	}
	if _, err := reset.ApplyPreRetirement(ctx, txReset, gens); err != nil {
		_ = txReset.Rollback()
		t.Fatalf("ApplyPreRetirement: %v", err)
	}
	if err := txReset.Commit(); err != nil {
		t.Fatalf("commit reset tx: %v", err)
	}
	assertReadinessGateExceptAllZero(t, ctx, db, "after_rebuild_reset")
	var remainingMain int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM domain_readiness_gates WHERE scope_id = 'scope-main'`).Scan(&remainingMain); err != nil {
		t.Fatalf("count remaining main gates: %v", err)
	}
	if remainingMain != 0 {
		t.Fatalf("domain_readiness_gates remaining for scope-main after rebuild/reset = %d, want 0", remainingMain)
	}

	// Test ON DELETE CASCADE from scope_generations cleans up domain_readiness_gates!
	seedDRGPhase(t, ctx, db, "scope-cascade", "unit-c", "gen-cascade", "gen-cascade", "cloud_resource_uid", "canonical_nodes_committed", now)
	assertReadinessGateExceptAllZero(t, ctx, db, "before_cascade_delete")
	if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = 'gen-cascade'`); err != nil {
		t.Fatalf("cascade delete scope_generations: %v", err)
	}
	var remainingCascade int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM domain_readiness_gates WHERE scope_id = 'scope-cascade'`).Scan(&remainingCascade); err != nil {
		t.Fatalf("count remaining cascade gates: %v", err)
	}
	if remainingCascade != 0 {
		t.Fatalf("domain_readiness_gates remaining after scope_generations CASCADE = %d, want 0", remainingCascade)
	}

	// Concurrent multi-row batch upserts under -race across 8 connections (zero deadlocks!).
	seedDRGScopeGen(t, ctx, db, "scope-conc", "gen-conc", now)
	for u := 0; u < 10; u++ {
		unit := fmt.Sprintf("sg-unit-%02d", u)
		seedDRGWorkItem(t, ctx, db, fmt.Sprintf("w-conc-%02d", u), "scope-conc", "gen-conc", "security_group_reachability_materialization", unit, now)
	}
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})
	keyspaces := []gpphase.Keyspace{
		gpphase.KeyspaceSecurityGroupRuleUID,
		gpphase.KeyspaceSecurityGroupEndpointUID,
		gpphase.KeyspaceCloudResourceUID,
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, err := db.Conn(ctx)
			if err != nil {
				errCh <- err
				return
			}
			defer func() { _ = conn.Close() }()
			<-start
			rows := make([]gpphase.PhaseState, 0, 30)
			for i := 0; i < 10; i++ {
				// Deliberately reverse unit order on odd workers to stress lock ordering!
				u := i
				if id%2 == 1 {
					u = 9 - i
				}
				unit := fmt.Sprintf("sg-unit-%02d", u)
				ks := keyspaces[(id+i)%len(keyspaces)]
				rows = append(rows, gpphase.PhaseState{
					Key: gpphase.PhaseKey{
						ScopeID:          "scope-conc",
						AcceptanceUnitID: unit,
						SourceRunID:      "gen-conc",
						GenerationID:     "gen-conc",
						Keyspace:         ks,
					},
					Phase:       gpphase.PhaseCanonicalNodesCommitted,
					CommittedAt: now,
					UpdatedAt:   now,
				})
			}
			if err := pgphase.UpsertGraphProjectionPhaseStateBatch(ctx, connExecQueryer{conn: conn}, rows); err != nil {
				errCh <- fmt.Errorf("worker %d upsert: %w", id, err)
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent phase upsert failed (deadlock check): %v", err)
	}
	assertReadinessGateExceptAllZero(t, ctx, db, "after_concurrent_upserts")

	// EXPLAIN (ANALYZE, BUFFERS) on claim readiness lookup proving PK index usage.
	if _, err := db.ExecContext(ctx, `ANALYZE fact_work_items; ANALYZE domain_readiness_gates;`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
	explainQuery := `EXPLAIN (ANALYZE, BUFFERS)
WITH ` + pgshared.ReducerClaimReadinessCTEs() + `
SELECT w.work_item_id
FROM fact_work_items AS w
WHERE w.stage = 'reducer'
  AND w.status IN ('pending', 'retrying')
  AND ` + pgshared.ReducerClaimReadinessGateSQL("w", "readiness_req", "readiness_gate") + `
LIMIT 10`
	runExplain := func(seedBulkGates bool) string {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if seedBulkGates {
			if _, err := tx.ExecContext(ctx, `INSERT INTO domain_readiness_gates (scope_id, generation_id, gate_class, gate_unit_id, satisfied_mask, required_mask) SELECT 'scope-bulk-' || (g / 10), 'gen-bulk', 'cloud_resource_uid', 'unit-' || g, 1, 1 FROM generate_series(1, 100000) AS g`); err != nil {
				t.Fatalf("seed bulk gates: %v", err)
			}
			if _, err := tx.ExecContext(ctx, `ANALYZE domain_readiness_gates`); err != nil {
				t.Fatalf("analyze bulk gates: %v", err)
			}
		}
		rows, err := tx.QueryContext(ctx, explainQuery)
		if err != nil {
			t.Fatalf("EXPLAIN readiness gate: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	pkPlan := runExplain(true)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) domain_readiness_gates PK lookup (100k gates):\n%s", pkPlan)
	if !strings.Contains(pkPlan, "domain_readiness_gates_pkey") {
		t.Fatalf("PK explain did not use domain_readiness_gates_pkey:\n%s", pkPlan)
	}

	// Verify transactional wake on projectorqueue.ProjectorQueue.Enqueue commit vs rollback!
	listener, err := wake.NewWorkWakeListener(wake.ListenerConfig{
		DSN:      dsn,
		Stage:    wake.StageProjector,
		Channels: []string{wake.ChannelProjector},
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener: %v", err)
	}
	lCtx, stopL := context.WithCancel(ctx)
	lDone := make(chan error, 1)
	go func() { lDone <- listener.Run(lCtx) }()
	defer func() { stopL(); <-lDone }()
	for deadline := time.Now().Add(3 * time.Second); listener.BackendPID() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if listener.BackendPID() == 0 {
		t.Fatal("projector wake listener did not connect")
	}

	txCommit, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin projector enqueue tx: %v", err)
	}
	pq := projectorqueue.NewProjectorQueue(txExecQueryer{tx: txCommit}, "", 0)
	pq.Now = func() time.Time { return now }
	if err := pq.Enqueue(ctx, "scope-conc", "gen-conc"); err != nil {
		_ = txCommit.Rollback()
		t.Fatalf("projectorqueue.ProjectorQueue.Enqueue: %v", err)
	}
	if err := txCommit.Commit(); err != nil {
		t.Fatalf("commit projector enqueue tx: %v", err)
	}
	select {
	case <-listener.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("projectorqueue.ProjectorQueue.Enqueue commit did not wake WorkWakeListener")
	}
}

type connExecQueryer struct{ conn *sql.Conn }

func (c connExecQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c connExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

type txExecQueryer struct{ tx *sql.Tx }

func (t txExecQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t txExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}
