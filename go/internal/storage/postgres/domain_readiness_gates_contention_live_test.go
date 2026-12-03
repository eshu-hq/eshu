// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11941 Stage 1 live PostgreSQL 18 proof: EXPLAIN (ANALYZE, BUFFERS) on exact production claimReducerWorkBatchQuery and claimReducerWorkQuery over populated ANALYZEd gated domains proving domain_readiness_gates_pkey index scans with zero Seq Scan on domain_readiness_gates, plus multi-worker -race contention, expired-lease reclaim, push-wake delivery, and re-ingestion quiescence
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
)

func openProductionClaimProofDB(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin db: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })

	schemaName := fmt.Sprintf("drg_claim_proof_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
	})

	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open proof pool: %v", err)
	}
	pool.SetMaxOpenConns(20)
	t.Cleanup(func() { _ = pool.Close() })

	initConn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatalf("open init conn: %v", err)
	}
	if err := createReducerClaimBenchmarkSchema(ctx, connExecQueryer{conn: initConn}, schemaName); err != nil {
		_ = initConn.Close()
		t.Fatalf("createReducerClaimBenchmarkSchema: %v", err)
	}
	_ = initConn.Close()

	// Re-open pool with search_path baked into connection options so every
	// pooled connection resolves tables in the isolated schema.
	sep := "&"
	if !strings.Contains(dsn, "?") {
		sep = "?"
	}
	scopedDSN := dsn + sep + "search_path=" + schemaName + ",public"
	scopedDB, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped pool: %v", err)
	}
	scopedDB.SetMaxOpenConns(20)
	t.Cleanup(func() { _ = scopedDB.Close() })
	return scopedDB, schemaName
}

type explainPlanNode struct {
	NodeType     string            `json:"Node Type"`
	RelationName string            `json:"Relation Name"`
	IndexName    string            `json:"Index Name"`
	Alias        string            `json:"Alias"`
	ActualRows   float64           `json:"Actual Rows"`
	ActualLoops  float64           `json:"Actual Loops"`
	HeapFetches  float64           `json:"Heap Fetches"`
	Plans        []explainPlanNode `json:"Plans"`
}

type explainRoot struct {
	Plan          explainPlanNode `json:"Plan"`
	PlanningTime  float64         `json:"Planning Time"`
	ExecutionTime float64         `json:"Execution Time"`
}

func collectRelationScans(node explainPlanNode, relation string, out *[]explainPlanNode) {
	if node.RelationName == relation {
		*out = append(*out, node)
	}
	for _, child := range node.Plans {
		collectRelationScans(child, relation, out)
	}
}

// TestDomainReadinessGatesProductionClaimExplainLive proves that BOTH exact
// production claim queries (claimReducerWorkBatchQuery and claimReducerWorkQuery)
// use Index Scan on domain_readiness_gates_pkey with ZERO Seq Scan on
// domain_readiness_gates when gated-domain rows are populated and ANALYZEd.
func TestDomainReadinessGatesProductionClaimExplainLive(t *testing.T) {
	dsn := domainReadinessGatesLiveDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run live PG18 production ClaimBatch EXPLAIN proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	database, _ := openProductionClaimProofDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 3, 14, 0, 0, 0, time.UTC)

	// Seed 200 scopes/generations with 20,000 gated-domain readiness rows via
	// the real graph_projection_phase_state trigger, plus pending gated reducer
	// work items (ready and unready mix) so the planner executes the real
	// readiness_missing and stale-gate paths on non-empty tables.
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
)
SELECT 'scope-exp-' || g, 'cloud_account', 'aws', 'aws-exp-' || g, 'aws', 'aws-exp-' || g,
       $1, $1, 'active', 'gen-exp-' || g, '{}'::jsonb
FROM generate_series(1, 200) AS g`, now); err != nil {
		t.Fatalf("seed scopes: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
)
SELECT 'gen-exp-' || g, 'scope-exp-' || g, 'snapshot', $1, $1, 'active', $1, '{}'::jsonb
FROM generate_series(1, 200) AS g`, now); err != nil {
		t.Fatalf("seed generations: %v", err)
	}
	// Trigger populates 2 * 6500 = 13,000 rows in domain_readiness_gates across
	// gate_class equivalence classes (cloud_resource_uid + security_group_reachability).
	if _, err := database.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
)
SELECT 'scope-exp-' || ((g - 1) % 200 + 1),
       'unit-' || g,
       'gen-exp-' || ((g - 1) % 200 + 1),
       'gen-exp-' || ((g - 1) % 200 + 1),
       'cloud_resource_uid',
       'canonical_nodes_committed',
       $1, $1
FROM generate_series(1, 6500) AS g`, now); err != nil {
		t.Fatalf("seed phase state: %v", err)
	}
	// Seed 40 gated-domain work items (20 ready aws_relationship_materialization,
	// 20 unready security_group_reachability_materialization).
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
    status, payload, created_at, updated_at
)
SELECT 'work-exp-' || g,
       'scope-exp-' || ((g - 1) % 200 + 1),
       'gen-exp-' || ((g - 1) % 200 + 1),
       'reducer',
       CASE WHEN g % 2 = 0 THEN 'aws_relationship_materialization' ELSE 'security_group_reachability_materialization' END,
       'platform_graph',
       'ck-exp-' || g,
       'pending',
       jsonb_build_object('entity_key', 'unit-' || g, 'source_system', 'aws'),
       $1, $1
FROM generate_series(1, 40) AS g`, now); err != nil {
		t.Fatalf("seed gated work items: %v", err)
	}
	if _, err := database.ExecContext(ctx, "VACUUM ANALYZE domain_readiness_gates"); err != nil {
		t.Fatalf("VACUUM ANALYZE domain_readiness_gates: %v", err)
	}
	for _, tbl := range []string{"ingestion_scopes", "scope_generations", "fact_work_items", "graph_projection_phase_state"} {
		if _, err := database.ExecContext(ctx, "ANALYZE "+tbl); err != nil {
			t.Fatalf("ANALYZE %s: %v", tbl, err)
		}
	}

	var gateRows int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM domain_readiness_gates`).Scan(&gateRows); err != nil {
		t.Fatalf("count domain_readiness_gates: %v", err)
	}
	if gateRows < 10000 {
		t.Fatalf("domain_readiness_gates rows = %d, want >= 10000", gateRows)
	}

	assertExplainUsesPKNoSeqScan := func(label, query string, args ...any) {
		t.Helper()
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("[%s] begin tx: %v", label, err)
		}
		defer func() { _ = tx.Rollback() }()

		var rawJSON string
		if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&rawJSON); err != nil {
			t.Fatalf("[%s] EXPLAIN JSON failed: %v", label, err)
		}
		var roots []explainRoot
		if err := json.Unmarshal([]byte(rawJSON), &roots); err != nil {
			t.Fatalf("[%s] unmarshal EXPLAIN JSON: %v", label, err)
		}
		if len(roots) == 0 {
			t.Fatalf("[%s] empty EXPLAIN JSON", label)
		}
		var scans []explainPlanNode
		collectRelationScans(roots[0].Plan, "domain_readiness_gates", &scans)
		if len(scans) == 0 {
			t.Fatalf("[%s] EXPLAIN plan has zero scans of domain_readiness_gates:\n%s", label, rawJSON)
		}
		pkeyScans, indexOnlyScans := 0, 0
		var heapFetches float64
		for _, scan := range scans {
			if scan.NodeType == "Seq Scan" {
				t.Fatalf("[%s] forbidden Seq Scan on domain_readiness_gates (alias=%s):\n%s", label, scan.Alias, rawJSON)
			}
			if scan.IndexName == "domain_readiness_gates_pkey" {
				pkeyScans++
				if scan.NodeType == "Index Only Scan" {
					indexOnlyScans++
				}
				heapFetches += scan.HeapFetches
			}
		}
		if pkeyScans == 0 || indexOnlyScans == 0 || heapFetches != 0 {
			t.Fatalf("[%s] expected Index Only Scan on domain_readiness_gates_pkey with 0 heap fetches (pkey=%d index_only=%d heap=%.0f scans=%+v)", label, pkeyScans, indexOnlyScans, heapFetches, scans)
		}
		if roots[0].Plan.ActualRows < 1 {
			t.Fatalf("[%s] expected claimed rows >= 1, got %.0f", label, roots[0].Plan.ActualRows)
		}
		t.Logf("[%s] gate_rows=%d claimed_rows=%.0f planning_ms=%.3f execution_ms=%.3f index_only_scans=%d heap_fetches=%.0f seq_scans=0",
			label, gateRows, roots[0].Plan.ActualRows, roots[0].PlanningTime, roots[0].ExecutionTime, indexOnlyScans, heapFetches)
	}

	leaseUntil := now.Add(time.Minute)
	var allDomains []string
	assertExplainUsesPKNoSeqScan("ClaimBatch", claimReducerWorkBatchQuery,
		now, allDomains, "explain-owner", leaseUntil, false, 0, 0, 16)
	assertExplainUsesPKNoSeqScan("Claim", claimReducerWorkQuery,
		now, allDomains, "explain-owner", leaseUntil, false, 0, 0)
}

// TestDomainReadinessGatesMultiWorkerContentionAndConvergenceLive proves
// concurrent Enqueue + GraphProjectionPhaseStateStore.Upsert + ClaimBatch +
// Ack + expired-lease reclaim + push-wake delivery + re-ingestion quiescence
// under -race with zero deadlocks and 100% completion.
func TestDomainReadinessGatesMultiWorkerContentionAndConvergenceLive(t *testing.T) {
	dsn := domainReadinessGatesLiveDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run live PG18 contention & convergence proof")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	database, _ := openProductionClaimProofDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 3, 15, 0, 0, 0, time.UTC)

	listener, err := wake.NewWorkWakeListener(wake.ListenerConfig{
		DSN:      dsn,
		Stage:    wake.StageReducer,
		Channels: []string{wake.ChannelReducerAll},
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener: %v", err)
	}
	lCtx, stopListener := context.WithCancel(ctx)
	lDone := make(chan error, 1)
	go func() { lDone <- listener.Run(lCtx) }()
	defer func() { stopListener(); <-lDone }()
	for deadline := time.Now().Add(3 * time.Second); listener.BackendPID() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if listener.BackendPID() == 0 {
		t.Fatal("reducer work-wake listener did not connect")
	}

	const scopeCount = 8
	for s := 0; s < scopeCount; s++ {
		seedDRGScopeGen(t, ctx, database, fmt.Sprintf("scope-cw-%02d", s), fmt.Sprintf("gen-cw1-%02d", s), now)
	}

	// Seed one expired-lease item that workers must reclaim cleanly.
	expiredID := "work-cw-expired-lease"
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
    status, attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at
) VALUES (
    $1, 'scope-cw-00', 'gen-cw1-00', 'reducer', 'code_call_materialization', 'code_graph', 'ck-expired',
    'claimed', 1, 'dead-worker', $2, $2, '{"entity_key":"exp-1","source_system":"git"}'::jsonb, $2, $2
)`, expiredID, now.Add(-2*time.Minute)); err != nil {
		t.Fatalf("seed expired lease item: %v", err)
	}

	// Build wave-1 intents: 3 gated domains + 1 ungated domain per scope = 32 + 1 expired = 33 items.
	buildWaveIntents := func(genTag string) []runtime.ReducerIntent {
		intents := make([]runtime.ReducerIntent, 0, scopeCount*4)
		for s := 0; s < scopeCount; s++ {
			scopeID := fmt.Sprintf("scope-cw-%02d", s)
			genID := fmt.Sprintf("gen-%s-%02d", genTag, s)
			unit := fmt.Sprintf("unit-%s-%02d", genTag, s)
			for _, dom := range []reducercontract.Domain{
				reducer.DomainAWSRelationshipMaterialization,
				reducer.DomainSecurityGroupReachabilityMaterialization,
				reducer.DomainEC2UsesProfileMaterialization,
				reducer.DomainCodeCallMaterialization,
			} {
				intents = append(intents, runtime.ReducerIntent{
					ScopeID:      scopeID,
					GenerationID: genID,
					Domain:       dom,
					EntityKey:    unit,
					Reason:       "contention-proof",
					FactID:       fmt.Sprintf("fact-%s-%02d-%s", genTag, s, dom),
					SourceSystem: "aws",
				})
			}
		}
		return intents
	}

	publishWavePhases := func(genTag string) error {
		phaseStore := NewGraphProjectionPhaseStateStore(SQLDB{DB: database})
		var rows []gpphase.PhaseState
		for s := 0; s < scopeCount; s++ {
			scopeID := fmt.Sprintf("scope-cw-%02d", s)
			genID := fmt.Sprintf("gen-%s-%02d", genTag, s)
			unit := fmt.Sprintf("unit-%s-%02d", genTag, s)
			for _, ks := range []gpphase.Keyspace{
				gpphase.KeyspaceCloudResourceUID,
				gpphase.KeyspaceSecurityGroupRuleUID,
				gpphase.KeyspaceSecurityGroupEndpointUID,
			} {
				rows = append(rows, gpphase.PhaseState{
					Key: gpphase.PhaseKey{
						ScopeID: scopeID, AcceptanceUnitID: unit,
						SourceRunID: genID, GenerationID: genID, Keyspace: ks,
					},
					Phase: gpphase.PhaseCanonicalNodesCommitted, CommittedAt: now, UpdatedAt: now,
				})
			}
			for _, prefix := range []string{"ec2_instance_node_materialization:", "aws_resource_materialization:"} {
				rows = append(rows, gpphase.PhaseState{
					Key: gpphase.PhaseKey{
						ScopeID: scopeID, AcceptanceUnitID: prefix + scopeID,
						SourceRunID: genID, GenerationID: genID, Keyspace: gpphase.KeyspaceCloudResourceUID,
					},
					Phase: gpphase.PhaseCanonicalNodesCommitted, CommittedAt: now, UpdatedAt: now,
				})
			}
		}
		return phaseStore.Upsert(ctx, rows)
	}

	var wakeSignals atomic.Int64
	var completedCount atomic.Int64
	workerErrs := make(chan error, 8)
	runWave := func(genTag string, wantTotal int) {
		waveIntents := buildWaveIntents(genTag)
		var prodWG sync.WaitGroup
		prodWG.Add(2)
		go func() {
			defer prodWG.Done()
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				workerErrs <- fmt.Errorf("begin enqueue tx: %w", err)
				return
			}
			q := ReducerQueue{database: txExecQueryer{tx: tx}, Now: func() time.Time { return now }}
			if _, err := q.Enqueue(wake.WithTxCoalescer(ctx), waveIntents); err != nil {
				_ = tx.Rollback()
				workerErrs <- fmt.Errorf("enqueue wave %s: %w", genTag, err)
				return
			}
			if err := tx.Commit(); err != nil {
				workerErrs <- fmt.Errorf("commit enqueue wave %s: %w", genTag, err)
			}
		}()
		go func() {
			defer prodWG.Done()
			time.Sleep(20 * time.Millisecond)
			if err := publishWavePhases(genTag); err != nil {
				workerErrs <- fmt.Errorf("publish phases wave %s: %w", genTag, err)
			}
		}()

		waveCtx, stopWave := context.WithCancel(ctx)
		var consWG sync.WaitGroup
		for w := 0; w < 4; w++ {
			consWG.Add(1)
			go func(workerID int) {
				defer consWG.Done()
				q := ReducerQueue{
					database:      SQLDB{DB: database},
					LeaseOwner:    fmt.Sprintf("cw-worker-%d", workerID),
					LeaseDuration: time.Minute,
					Now:           func() time.Time { return now },
				}
				for {
					if int(completedCount.Load()) >= wantTotal {
						return
					}
					batch, err := q.ClaimBatch(waveCtx, 4)
					if err != nil {
						if waveCtx.Err() != nil {
							return
						}
						workerErrs <- fmt.Errorf("worker %d ClaimBatch: %w", workerID, err)
						return
					}
					if len(batch) == 0 {
						select {
						case <-waveCtx.Done():
							return
						case <-listener.Wake():
							wakeSignals.Add(1)
						case <-time.After(25 * time.Millisecond):
						}
						continue
					}
					for _, item := range batch {
						if err := q.Ack(waveCtx, item, reducercontract.Result{Status: reducer.ResultStatusSucceeded}); err != nil {
							workerErrs <- fmt.Errorf("worker %d Ack(%s): %w", workerID, item.IntentID, err)
							return
						}
						if int(completedCount.Add(1)) >= wantTotal {
							stopWave()
							return
						}
					}
				}
			}(w)
		}
		prodWG.Wait()
		consWG.Wait()
		stopWave()
		select {
		case err := <-workerErrs:
			t.Fatalf("wave %s contention error: %v", genTag, err)
		default:
		}
	}

	// Wave 1: 32 wave-1 items + 1 expired-lease item = 33 items.
	runWave("cw1", scopeCount*4+1)

	// Re-ingestion wave 2: supersede gen-cw1 -> gen-cw2 on all scopes and converge to quiescence.
	for s := 0; s < scopeCount; s++ {
		scopeID := fmt.Sprintf("scope-cw-%02d", s)
		oldGen := fmt.Sprintf("gen-cw1-%02d", s)
		newGen := fmt.Sprintf("gen-cw2-%02d", s)
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, oldGen, now.Add(time.Minute)); err != nil {
			t.Fatalf("supersede %s: %v", oldGen, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3, '{}'::jsonb)`, newGen, scopeID, now.Add(time.Minute)); err != nil {
			t.Fatalf("seed gen2 %s: %v", newGen, err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, newGen); err != nil {
			t.Fatalf("activate %s: %v", newGen, err)
		}
	}
	runWave("cw2", scopeCount*8+1)

	var nonSucceeded int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE status <> 'succeeded'`).Scan(&nonSucceeded); err != nil {
		t.Fatalf("count non-succeeded: %v", err)
	}
	if nonSucceeded != 0 {
		t.Fatalf("non-succeeded work items after wave1+wave2 = %d, want 0", nonSucceeded)
	}
	var expiredStatus string
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, expiredID).Scan(&expiredStatus); err != nil {
		t.Fatalf("check expired item status: %v", err)
	}
	if expiredStatus != "succeeded" {
		t.Fatalf("expired-lease item status = %q, want succeeded", expiredStatus)
	}
	if wakeSignals.Load() == 0 {
		t.Fatal("expected at least 1 push-wake signal during concurrent wave convergence, got 0")
	}
	assertReadinessGateExceptAllZero(t, ctx, database, "post_contention_wave2")
	t.Logf("multi-worker contention proof converged cleanly: completed=%d wake_signals=%d non_succeeded=0",
		completedCount.Load(), wakeSignals.Load())
}
