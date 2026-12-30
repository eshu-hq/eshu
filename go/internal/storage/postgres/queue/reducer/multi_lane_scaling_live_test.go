// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/evidence"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// TestReducerContentionGateMultiLaneBatchClaimExplainLive verifies
// EXPLAIN (ANALYZE, BUFFERS) on the shipped reducerqueue.ClaimReducerWorkBatchQuery with
// each of the four canonical stateless worker lane domain slices
// (ANY($2::text[])) on live PostgreSQL (#11939).
func TestReducerContentionGateMultiLaneBatchClaimExplainLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11939 multi-lane EXPLAIN proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Now().UTC().Add(-time.Hour)
	claimAt := time.Now().UTC()
	seedGateScope(t, ctx, db, "scope-11939-explain", "gen-11939-explain", now)

	laneSeedDomains := map[string][]reducercontract.Domain{
		reducer.WorkerLaneVulnImpact: {
			reducercontract.DomainSupplyChainImpact,
			reducercontract.DomainAdvisoryGroupProjection,
		},
		reducer.WorkerLaneCodeSearch: {
			reducercontract.DomainCodeImportRepoEdge,
			reducercontract.DomainEshuSearchDocument,
			reducercontract.DomainDocumentationMaterialization,
			reducercontract.DomainCodeCallMaterialization,
		},
		reducer.WorkerLaneCloudInfra: {
			reducercontract.DomainAWSResourceMaterialization,
			reducercontract.DomainCloudAssetResolution,
			reducercontract.DomainPlatformInfraMaterialization,
			reducercontract.DomainKubernetesWorkloadMaterialization,
		},
		reducer.WorkerLaneCorrelation: {
			reducercontract.DomainWorkloadIdentity,
			reducercontract.DomainWorkloadMaterialization,
			reducercontract.DomainPackageSourceCorrelation,
			reducercontract.DomainDeploymentMapping,
		},
	}

	// Seed 20,000 historical succeeded rows alongside 200 pending rows per lane
	// so Postgres planner statistics reflect a realistic production queue table
	// where active pending work is a small fraction of total fact_work_items.
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT format('exp11939-hist-%05s', i), 'scope-11939-explain', 'gen-11939-explain',
       'reducer',
       (ARRAY['supply_chain_impact','code_import_repo_edge','aws_resource_materialization','workload_materialization'])[(i % 4) + 1],
       'scope', format('exp11939-hk-%05s', i), 'succeeded', 1,
       jsonb_build_object('entity_key', format('hek-%05s', i), 'source_system', 'git'),
       $1::timestamptz - (i * interval '1 second'),
       $1::timestamptz - (i * interval '1 second')
FROM generate_series(0, 19999) AS i`, now.Add(-time.Hour))

	const rowsPerLane = 200
	lanes := reducer.CanonicalWorkerLanes()
	for laneIdx, lane := range lanes {
		domains := laneSeedDomains[lane.Name]
		domainNames := make([]string, len(domains))
		for i, d := range domains {
			domainNames[i] = string(d)
		}
		mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
)
SELECT format('exp11939-%s-%04s', $1::int, i), 'scope-11939-explain', 'gen-11939-explain',
       'reducer', ($2::text[])[(i % cardinality($2::text[])) + 1],
       'scope', format('exp11939-k-%s-%04s', $1::int, i), 'pending', 0,
       jsonb_build_object('entity_key', format('ek-%s-%04s', $1::int, i), 'source_system', 'git'),
       $3::timestamptz + (i * interval '1 millisecond'),
       $3::timestamptz + (i * interval '1 millisecond')
FROM generate_series(0, $4::int - 1) AS i`,
			laneIdx, domainNames, now, rowsPerLane)
	}
	mustExecGateArgs(t, ctx, db, `ANALYZE fact_work_items`)
	mustExecGateArgs(t, ctx, db, `ANALYZE ingestion_scopes`)
	mustExecGateArgs(t, ctx, db, `ANALYZE scope_generations`)

	for _, lane := range lanes {
		domainStrings := make([]string, len(lane.Domains))
		allowed := make(map[reducercontract.Domain]struct{}, len(lane.Domains))
		for i, d := range lane.Domains {
			domainStrings[i] = string(d)
			allowed[d] = struct{}{}
		}

		// EXPLAIN (ANALYZE, BUFFERS) inside a rolled-back transaction keeps the
		// seeded backlog identical across all four lane measurements.
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx for %s: %v", lane.Name, err)
		}
		rows, err := tx.QueryContext(
			ctx,
			"EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+reducerqueue.ClaimReducerWorkBatchQuery,
			claimAt,
			domainStrings,
			lane.Name+"-explain",
			claimAt.Add(time.Minute),
			8,
		)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("explain batch claim for %s: %v", lane.Name, err)
		}
		var planLines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				t.Fatalf("scan explain line for %s: %v", lane.Name, err)
			}
			planLines = append(planLines, line)
		}
		_ = rows.Close()
		_ = tx.Rollback()

		activeSection := strings.Join(planCTESection(t, planLines, "active_reducer_work"), "\n")
		baseSection := strings.Join(planCTESection(t, planLines, "base"), "\n")
		execTime := ""
		buffersLine := ""
		for _, line := range planLines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "Execution Time:") {
				execTime = trimmed
			}
			if buffersLine == "" && strings.HasPrefix(trimmed, "Buffers:") {
				buffersLine = trimmed
			}
		}
		t.Logf("lane=%s domains=%d %s %s", lane.Name, len(lane.Domains), execTime, buffersLine)
		t.Logf("lane=%s active_reducer_work CTE:\n%s", lane.Name, activeSection)

		if !strings.Contains(activeSection, "Index Scan") && !strings.Contains(activeSection, "Bitmap Index Scan") {
			t.Fatalf("lane %s active_reducer_work CTE did not use an index scan on fact_work_items:\n%s", lane.Name, activeSection)
		}
		if strings.Contains(activeSection, "Seq Scan on fact_work_items") {
			t.Fatalf("lane %s active_reducer_work CTE fell back to Seq Scan on fact_work_items:\n%s", lane.Name, activeSection)
		}
		if !strings.Contains(baseSection, "CTE Scan on active_reducer_work") {
			t.Fatalf("lane %s base CTE did not read from active_reducer_work:\n%s", lane.Name, baseSection)
		}

		// Execute a real ClaimBatch and confirm exact lane isolation.
		q := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, lane.Name+"-claim-check", time.Minute)
		q.ClaimDomains = lane.Domains
		claimed, err := q.ClaimBatch(ctx, 8)
		if err != nil {
			t.Fatalf("lane %s ClaimBatch(8) error = %v", lane.Name, err)
		}
		if len(claimed) != 8 {
			t.Fatalf("lane %s ClaimBatch(8) returned %d items, want 8", lane.Name, len(claimed))
		}
		for _, intent := range claimed {
			if _, ok := allowed[intent.Domain]; !ok {
				t.Fatalf("lane %s claimed cross-lane domain %q (work_item_id=%s)", lane.Name, intent.Domain, intent.IntentID)
			}
		}
	}
}

type multiLaneSpyWorkSource struct {
	inner           reducerqueue.ReducerQueue
	claimCalls      atomic.Int64
	claimBatchCalls atomic.Int64
}

func (s *multiLaneSpyWorkSource) Claim(ctx context.Context) (reducercontract.Intent, bool, error) {
	s.claimCalls.Add(1)
	return s.inner.Claim(ctx)
}

func (s *multiLaneSpyWorkSource) ClaimBatch(ctx context.Context, limit int) ([]reducercontract.Intent, error) {
	s.claimBatchCalls.Add(1)
	return s.inner.ClaimBatch(ctx, limit)
}

type multiLaneMaintenanceRebuilder struct {
	ticks atomic.Int64
	ready chan struct{}
	once  sync.Once
}

func (r *multiLaneMaintenanceRebuilder) RebuildAllCollectorEvidence(context.Context, any) error {
	r.ticks.Add(1)
	r.once.Do(func() { close(r.ready) })
	return nil
}

type multiLaneMaintenanceFreshness struct{}

func (multiLaneMaintenanceFreshness) LastCollectorEvidenceMaterializedAt(context.Context) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

type multiLaneExecutor struct {
	laneName string
	record   func(laneName string, intent reducercontract.Intent)
}

func (e multiLaneExecutor) Execute(_ context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	e.record(e.laneName, intent)
	return reducercontract.Result{Status: reducercontract.ResultStatusSucceeded}, nil
}

func openBoundedLanePool(t *testing.T, targetDSN string, maxOpen int) *sql.DB {
	t.Helper()
	pool, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open bounded lane pool: %v", err)
	}
	pool.SetMaxOpenConns(maxOpen)
	pool.SetMaxIdleConns(maxOpen)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

// TestReducerContentionGateMultiLaneScalingAndMaintenanceIsolationLive runs
// 2 concurrent replicas per canonical worker lane (8 worker Services, each
// with its own bounded Postgres connection pool) plus 1 MaintenanceOnly
// (Workers=0) Service concurrently against live PostgreSQL fact_work_items
// (#11939), proving zero cross-lane stealing, zero duplicate execution,
// zero livelocks, bounded per-lane pools, and zero queue claims from the
// maintenance-only replica.
func TestReducerContentionGateMultiLaneScalingAndMaintenanceIsolationLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11939 multi-replica scaling proof")
	}

	ctx := context.Background()
	adminDB, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	now := time.Now().UTC().Add(-10 * time.Minute)
	seedGateScope(t, ctx, adminDB, "scope-11939-scale", "gen-11939-scale", now)

	laneSeedDomains := map[string][]reducercontract.Domain{
		reducer.WorkerLaneVulnImpact: {
			reducercontract.DomainSupplyChainImpact,
			reducercontract.DomainAdvisoryGroupProjection,
		},
		reducer.WorkerLaneCodeSearch: {
			reducercontract.DomainCodeImportRepoEdge,
			reducercontract.DomainEshuSearchDocument,
			reducercontract.DomainDocumentationMaterialization,
			reducercontract.DomainCodeCallMaterialization,
		},
		reducer.WorkerLaneCloudInfra: {
			reducercontract.DomainAWSResourceMaterialization,
			reducercontract.DomainCloudAssetResolution,
			reducercontract.DomainPlatformInfraMaterialization,
			reducercontract.DomainKubernetesWorkloadMaterialization,
		},
		reducer.WorkerLaneCorrelation: {
			reducercontract.DomainWorkloadIdentity,
			reducercontract.DomainWorkloadMaterialization,
			reducercontract.DomainPackageSourceCorrelation,
			reducercontract.DomainDeploymentMapping,
		},
	}

	const (
		itemsPerLane   = 40
		replicasPerLan = 2
		poolMaxOpen    = 2
	)

	lanes := reducer.CanonicalWorkerLanes()
	ownerByItem := make(map[string]string, len(lanes)*itemsPerLane)
	totalItems := 0
	for _, lane := range lanes {
		domains := laneSeedDomains[lane.Name]
		for i := 0; i < itemsPerLane; i++ {
			itemID := fmt.Sprintf("ml11939-%s-%03d", lane.Name, i)
			domain := domains[i%len(domains)]
			// Share conflict keys across pairs of items inside each lane so
			// multi-replica batch claiming exercises intra-lane conflict fencing.
			conflictKey := fmt.Sprintf("%s-key-%02d", lane.Name, i/2)
			insertReducerFairnessWorkItem(t, ctx, adminDB, reducerFairnessWorkItem{
				workItemID:     itemID,
				scopeID:        "scope-11939-scale",
				generationID:   "gen-11939-scale",
				domain:         string(domain),
				conflictDomain: reducerqueue.ReducerConflictDomainScope,
				conflictKey:    conflictKey,
				sourceSystem:   "git",
				updatedAt:      now.Add(time.Duration(i) * time.Millisecond),
			})
			ownerByItem[itemID] = lane.Name
			totalItems++
		}
	}

	var (
		execMu        sync.Mutex
		execCountByID = make(map[string]int, totalItems)
		crossLaneErrs []string
		completed     atomic.Int64
		allDoneOnce   sync.Once
		allDone       = make(chan struct{})
	)
	recordExecution := func(laneName string, intent reducercontract.Intent) {
		execMu.Lock()
		execCountByID[intent.IntentID]++
		if wantLane := ownerByItem[intent.IntentID]; wantLane != laneName {
			crossLaneErrs = append(crossLaneErrs, fmt.Sprintf("item %s (domain %s) owned by %s executed by %s",
				intent.IntentID, intent.Domain, wantLane, laneName))
		}
		execMu.Unlock()
		if int(completed.Add(1)) >= totalItems {
			allDoneOnce.Do(func() { close(allDone) })
		}
	}

	runCtx, cancelRun := context.WithTimeout(ctx, 45*time.Second)
	defer cancelRun()

	var (
		wg         sync.WaitGroup
		errMu      sync.Mutex
		serviceErr error
		pools      = make([]*sql.DB, 0, len(lanes)*replicasPerLan+1)
	)
	recordErr := func(name string, err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if serviceErr == nil {
			serviceErr = fmt.Errorf("%s: %w", name, err)
		}
		errMu.Unlock()
		cancelRun()
	}

	// Start 2 independent replicas per canonical worker lane (8 total),
	// each with its own bounded Postgres connection pool and distinct LeaseOwner.
	for _, lane := range lanes {
		for replica := 0; replica < replicasPerLan; replica++ {
			lane := lane
			replica := replica
			pool := openBoundedLanePool(t, targetDSN, poolMaxOpen)
			pools = append(pools, pool)
			queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: pool}, fmt.Sprintf("%s-replica-%d", lane.Name, replica), 30*time.Second)
			queue.ClaimDomains = lane.Domains
			svc := engine.Service{
				PollInterval:      15 * time.Millisecond,
				WorkSource:        queue,
				Executor:          multiLaneExecutor{laneName: lane.Name, record: recordExecution},
				WorkSink:          queue,
				Heartbeater:       queue,
				HeartbeatInterval: 10 * time.Second,
				Workers:           2,
				BatchClaimSize:    4,
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				recordErr(queue.LeaseOwner, svc.Run(runCtx))
			}()
		}
	}

	// Start 1 MaintenanceOnly (Workers=0) replica with a spy-wrapped real queue.
	maintPool := openBoundedLanePool(t, targetDSN, poolMaxOpen)
	pools = append(pools, maintPool)
	maintSpy := &multiLaneSpyWorkSource{
		inner: reducerqueue.NewReducerQueue(postgres.SQLDB{DB: maintPool}, "reducer-maintenance-0", 30*time.Second),
	}
	maintReady := make(chan struct{})
	maintRebuilder := &multiLaneMaintenanceRebuilder{ready: maintReady}
	maintSvc := engine.Service{
		Workers:         0,
		MaintenanceOnly: true,
		WorkSource:      maintSpy,
		CollectorEvidenceSummaryMaintainer: &evidence.Maintainer{
			Rebuilder:    maintRebuilder,
			LeaseManager: intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: maintPool}),
			LeaseOwner:   "reducer-maintenance-0",
			Freshness:    multiLaneMaintenanceFreshness{},
			Interval:     50 * time.Millisecond,
		},
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		recordErr("reducer-maintenance-0", maintSvc.Run(runCtx))
	}()

	select {
	case <-allDone:
	case <-runCtx.Done():
		t.Fatalf("timed out waiting for all %d items to execute (completed=%d, serviceErr=%v)", totalItems, completed.Load(), serviceErr)
	}
	select {
	case <-maintReady:
	case <-runCtx.Done():
		t.Fatalf("maintenance side runner did not tick before timeout")
	}

	// Wait until all AckBatch updates commit so every seeded DB row is terminal 'succeeded'.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var remaining int
		if err := adminDB.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE work_item_id LIKE 'ml11939-%' AND status <> 'succeeded'`).Scan(&remaining); err != nil {
			t.Fatalf("count remaining items: %v", err)
		}
		if remaining == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify bounded per-lane pools before shutdown.
	for i, pool := range pools {
		stats := pool.Stats()
		if stats.MaxOpenConnections > poolMaxOpen || stats.OpenConnections > poolMaxOpen {
			t.Fatalf("pool[%d] exceeded bound: max=%d open=%d want <= %d", i, stats.MaxOpenConnections, stats.OpenConnections, poolMaxOpen)
		}
	}

	cancelRun()
	wg.Wait()

	if serviceErr != nil {
		t.Fatalf("service error during multi-lane run: %v", serviceErr)
	}
	if len(crossLaneErrs) > 0 {
		t.Fatalf("cross-lane stealing detected:\n%s", strings.Join(crossLaneErrs, "\n"))
	}
	if got := maintSpy.claimCalls.Load(); got != 0 {
		t.Fatalf("maintenance-only replica made %d Claim calls, want 0", got)
	}
	if got := maintSpy.claimBatchCalls.Load(); got != 0 {
		t.Fatalf("maintenance-only replica made %d ClaimBatch calls, want 0", got)
	}
	if got := maintRebuilder.ticks.Load(); got < 1 {
		t.Fatalf("maintenance side runner ticks = %d, want >= 1", got)
	}

	execMu.Lock()
	defer execMu.Unlock()
	if len(execCountByID) != totalItems {
		t.Fatalf("executed %d distinct items, want %d", len(execCountByID), totalItems)
	}
	for id, count := range execCountByID {
		if count != 1 {
			t.Fatalf("work item %q executed %d times, want exactly 1", id, count)
		}
	}

	var succeeded int
	if err := adminDB.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE work_item_id LIKE 'ml11939-%' AND status = 'succeeded'`).Scan(&succeeded); err != nil {
		t.Fatalf("count succeeded rows: %v", err)
	}
	if succeeded != totalItems {
		t.Fatalf("fact_work_items succeeded = %d, want %d", succeeded, totalItems)
	}
	t.Logf("multi-lane scaling proof passed: lanes=%d replicas_per_lane=%d items=%d maint_ticks=%d maint_claims=0 pool_bound=%d",
		len(lanes), replicasPerLan, totalItems, maintRebuilder.ticks.Load(), poolMaxOpen)
}
