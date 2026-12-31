// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	pgphase "github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

func openRepoDependencyDeadLetterLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"))
	if optIn != "1" {
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	if dsn == "" || optIn != "1" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN/DISPOSABLE=1 or ESHU_POSTGRES_DSN/DISPOSABLE=1")
	}
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, "repo_dep_dl")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

// TestRepoDependencyDeadLetterQueueOutcomesAndExplainAgainstPostgres proves
// #11874-D1 read-only probe, replay outcomes, and PK index-scan EXPLAIN plan.
func TestRepoDependencyDeadLetterQueueOutcomesAndExplainAgainstPostgres(t *testing.T) {
	database, ctx := openRepoDependencyDeadLetterLiveDB(t)
	suffix := testSuffix(t)
	scopeID, generationID, _ := refinalizeResetScope(t, ctx, database, suffix)
	entityKey := "repo:dl-outcome-" + suffix
	repoID := entityKey

	queue := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "dl-outcome-proof-"+suffix, time.Minute)
	intent := runtime.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainWorkloadMaterialization,
		EntityKey:    entityKey,
		Reason:       reducerqueue.WorkloadMaterializationReplayReason,
		SourceSystem: "reducer",
	}
	workItemID := reducerqueue.ReducerWorkItemID(intent)

	// Missing row must return false without mutating fact_work_items.
	dead, err := queue.IsWorkloadMaterializationDeadLettered(ctx, scopeID, generationID, entityKey)
	if err != nil || dead {
		t.Fatalf("missing row IsWorkloadMaterializationDeadLettered = (%v, %v), want (false, nil)", dead, err)
	}

	if _, err := queue.Enqueue(ctx, []runtime.ReducerIntent{intent}); err != nil {
		t.Fatalf("enqueue workload_materialization row: %v", err)
	}

	cases := []struct {
		status       string
		wantDead     bool
		wantOutcome  dependency.WorkloadMaterializationReplayOutcome
		wantReplayed bool
	}{
		{status: "pending", wantDead: false, wantOutcome: dependency.WorkloadMaterializationReplayScheduled, wantReplayed: true},
		{status: "succeeded", wantDead: false, wantOutcome: dependency.WorkloadMaterializationReplayScheduled, wantReplayed: true},
		{status: "superseded", wantDead: false, wantOutcome: dependency.WorkloadMaterializationReplaySuperseded, wantReplayed: false},
		{status: "failed", wantDead: false, wantOutcome: dependency.WorkloadMaterializationReplayNotScheduled, wantReplayed: false},
		{status: "dead_letter", wantDead: true, wantOutcome: dependency.WorkloadMaterializationReplayDeadLettered, wantReplayed: false},
	}

	for _, tc := range cases {
		if _, err := database.ExecContext(ctx, `
			UPDATE fact_work_items
			SET status = $2, attempt_count = 3, updated_at = '2026-11-30T12:00:00Z'::timestamptz
			WHERE work_item_id = $1
		`, workItemID, tc.status); err != nil {
			t.Fatalf("set status=%s: %v", tc.status, err)
		}

		gotDead, err := queue.IsWorkloadMaterializationDeadLettered(ctx, scopeID, generationID, entityKey)
		if err != nil {
			t.Fatalf("status=%s IsWorkloadMaterializationDeadLettered error = %v", tc.status, err)
		}
		if gotDead != tc.wantDead {
			t.Fatalf("status=%s IsWorkloadMaterializationDeadLettered = %v, want %v", tc.status, gotDead, tc.wantDead)
		}

		// Verify the probe did not mutate status, attempt_count, or updated_at.
		var afterStatus string
		var afterAttempts int
		var afterUpdatedAt time.Time
		if err := database.QueryRowContext(ctx, `
			SELECT status, attempt_count, updated_at
			FROM fact_work_items WHERE work_item_id = $1
		`, workItemID).Scan(&afterStatus, &afterAttempts, &afterUpdatedAt); err != nil {
			t.Fatalf("read row after probe: %v", err)
		}
		if afterStatus != tc.status || afterAttempts != 3 || !afterUpdatedAt.UTC().Equal(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)) {
			t.Fatalf("read-only probe mutated row: status=%q attempts=%d updated_at=%s", afterStatus, afterAttempts, afterUpdatedAt.UTC())
		}

		outcome, err := queue.ReplayWorkloadMaterializationOutcome(ctx, scopeID, generationID, entityKey)
		if err != nil || outcome != tc.wantOutcome {
			t.Fatalf("status=%s ReplayWorkloadMaterializationOutcome = (%q, %v), want (%q, nil)", tc.status, outcome, err, tc.wantOutcome)
		}

		// Reset status before testing fenced outcome + boolean wrapper.
		if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = $2 WHERE work_item_id = $1`, workItemID, tc.status); err != nil {
			t.Fatalf("reset status=%s for fenced replay: %v", tc.status, err)
		}
		fencedOutcome, err := queue.ReplayWorkloadMaterializationForFenceOutcome(ctx, scopeID, generationID, entityKey, repoID, "fence-"+tc.status)
		if err != nil || fencedOutcome != tc.wantOutcome {
			t.Fatalf("status=%s ReplayWorkloadMaterializationForFenceOutcome = (%q, %v), want (%q, nil)", tc.status, fencedOutcome, err, tc.wantOutcome)
		}
		if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = $2 WHERE work_item_id = $1`, workItemID, tc.status); err != nil {
			t.Fatalf("reset status=%s for bool wrapper: %v", tc.status, err)
		}
		replayed, err := queue.ReplayWorkloadMaterialization(ctx, scopeID, generationID, entityKey)
		if err != nil || replayed != tc.wantReplayed {
			t.Fatalf("status=%s ReplayWorkloadMaterialization = (%v, %v), want (%v, nil)", tc.status, replayed, err, tc.wantReplayed)
		}
	}

	// Leave the target row in dead_letter and populate 5,000 realistic rows
	// for a real planner EXPLAIN (ANALYZE, BUFFERS) check.
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = $1`, workItemID); err != nil {
		t.Fatalf("set dead_letter for EXPLAIN: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
		INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain, status,
			payload, created_at, updated_at
		)
		SELECT
			'wi-scale-' || $1 || '-' || g,
			$2,
			$3,
			'reducer',
			'workload_materialization',
			CASE WHEN g % 50 = 0 THEN 'dead_letter' WHEN g % 2 = 0 THEN 'succeeded' ELSE 'pending' END,
			'{}'::jsonb,
			now(),
			now()
		FROM generate_series(1, 5000) AS g
	`, suffix, scopeID, generationID); err != nil {
		t.Fatalf("seed 5000 fact_work_items rows: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE fact_work_items`); err != nil {
		t.Fatalf("ANALYZE fact_work_items: %v", err)
	}

	plan := explainAnalyzeBuffers(t, ctx, database, reducerqueue.WorkloadMaterializationDeadLetteredQuery, workItemID, scopeID, generationID)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) reducerqueue.WorkloadMaterializationDeadLetteredQuery (5001 rows):\n%s", plan)
	if strings.Contains(plan, "Seq Scan") {
		t.Fatalf("unexpected Seq Scan in reducerqueue.WorkloadMaterializationDeadLetteredQuery plan:\n%s", plan)
	}
	if !strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Index Only Scan") {
		t.Fatalf("expected Index Scan in reducerqueue.WorkloadMaterializationDeadLetteredQuery plan:\n%s", plan)
	}

	// Measure 100 PK-indexed healthy-row dead-letter probes against the 5,001-row table.
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = $1`, workItemID); err != nil {
		t.Fatalf("set succeeded for probe latency check: %v", err)
	}
	const probeSamples = 100
	durations := make([]time.Duration, 0, probeSamples)
	var totalProbe time.Duration
	for range probeSamples {
		start := time.Now()
		dead, err := queue.IsWorkloadMaterializationDeadLettered(ctx, scopeID, generationID, entityKey)
		elapsed := time.Since(start)
		if err != nil || dead {
			t.Fatalf("healthy probe sample = (%v, %v), want (false, nil)", dead, err)
		}
		durations = append(durations, elapsed)
		totalProbe += elapsed
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	t.Logf("healthy IsWorkloadMaterializationDeadLettered PK lookup (n=%d, 5001 rows): avg=%s p50=%s p95=%s max=%s",
		probeSamples, totalProbe/probeSamples, durations[probeSamples/2], durations[95], durations[probeSamples-1])
}

type countingDeadLetterLiveQueue struct {
	reducerqueue.ReducerQueue
	mu         sync.Mutex
	probeCount int
	probeTotal time.Duration
}

func (q *countingDeadLetterLiveQueue) IsWorkloadMaterializationDeadLettered(
	ctx context.Context,
	scopeID, generationID, entityKey string,
) (bool, error) {
	start := time.Now()
	dead, err := q.ReducerQueue.IsWorkloadMaterializationDeadLettered(ctx, scopeID, generationID, entityKey)
	elapsed := time.Since(start)
	q.mu.Lock()
	q.probeCount++
	q.probeTotal += elapsed
	q.mu.Unlock()
	return dead, err
}

func (q *countingDeadLetterLiveQueue) stats() (int, time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.probeCount, q.probeTotal
}

// TestRepoDependencyDeadLetterHealthyPartitionProbeOverheadAgainstPostgres
// proves a healthy acceptance unit pays 1 dead-letter probe and 1 freshness check per cycle.
func TestRepoDependencyDeadLetterHealthyPartitionProbeOverheadAgainstPostgres(t *testing.T) {
	database, ctx := openRepoDependencyDeadLetterLiveDB(t)
	suffix := testSuffix(t)
	scopeID, genID, _ := refinalizeResetScope(t, ctx, database, suffix+"-healthy")
	repoID := "repo:dl-healthy-" + suffix
	now := time.Now().UTC()

	intentID := "dl-healthy-" + suffix
	if err := intentsstore.NewSharedIntentAcceptanceWriter(SQLDB{DB: database}).UpsertIntents(ctx, []sharedintent.Row{{
		IntentID:         intentID,
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     "dep:" + repoID + "->target-0",
		ScopeID:          scopeID,
		AcceptanceUnitID: repoID,
		RepositoryID:     repoID,
		SourceRunID:      "repo_dependency:" + scopeID,
		GenerationID:     genID,
		CreatedAt:        now,
		Payload: map[string]any{
			"repo_id":           repoID,
			"target_repo_id":    "repo:target-healthy",
			"relationship_type": "DEPENDS_ON",
			"evidence_source":   crossrepo.CrossRepoEvidenceSource,
		},
	}}); err != nil {
		t.Fatalf("seed healthy repo_dependency intent: %v", err)
	}

	baseQueue := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "dl-healthy-"+suffix, time.Minute)
	workloadIntent := runtime.ReducerIntent{
		ScopeID: scopeID, GenerationID: genID,
		Domain: reducer.DomainWorkloadMaterialization, EntityKey: repoID,
		Reason: reducerqueue.WorkloadMaterializationReplayReason, SourceSystem: "reducer",
	}
	if _, err := baseQueue.Enqueue(ctx, []runtime.ReducerIntent{workloadIntent}); err != nil {
		t.Fatalf("enqueue healthy workload item: %v", err)
	}
	countingQueue := &countingDeadLetterLiveQueue{ReducerQueue: baseQueue}

	baseFreshness := NewGenerationFreshnessCheck(SQLDB{DB: database})
	var freshnessMu sync.Mutex
	var freshnessCount int
	var freshnessTotal time.Duration
	countingFreshness := func(ctx context.Context, sID, gID string) (bool, error) {
		start := time.Now()
		current, err := baseFreshness(ctx, sID, gID)
		elapsed := time.Since(start)
		freshnessMu.Lock()
		freshnessCount++
		freshnessTotal += elapsed
		freshnessMu.Unlock()
		return current, err
	}

	writer := &causalFenceEdgeWriter{}
	runner := deadLetterLiveRunner(database, baseQueue, writer, suffix+"-healthy", 1)
	runner.WorkloadMaterializationReplayer = countingQueue
	runner.GenerationFreshness = countingFreshness

	cycleStart := time.Now()
	stop := startCausalFenceRunner(ctx, t, runner)
	waitForCausalFence(t, ctx, func() bool {
		return sharedIntentCompleted(t, ctx, database, intentID)
	})
	stop()
	cycleElapsed := time.Since(cycleStart)

	probeCount, probeTotal := countingQueue.stats()
	freshnessMu.Lock()
	gotFreshnessCount := freshnessCount
	gotFreshnessTotal := freshnessTotal
	freshnessMu.Unlock()

	if probeCount != 1 {
		t.Fatalf("healthy unit dead-letter probes = %d, want 1 (per-cycle cache must eliminate duplicate pre-write probe)", probeCount)
	}
	if gotFreshnessCount != 1 {
		t.Fatalf("healthy unit generation-freshness checks = %d, want 1 (per-cycle cache must eliminate duplicate freshness check)", gotFreshnessCount)
	}
	t.Logf("healthy-unit live cycle overhead: dead_letter_probes=%d (%s) freshness_checks=%d (%s) cycle_wall=%s writes=%d",
		probeCount, probeTotal, gotFreshnessCount, gotFreshnessTotal, cycleElapsed.Round(time.Millisecond), writer.writeCount())
}

// TestRepoDependencyDeadLetterIsolationContentionAndRecoveryAgainstPostgres
// proves #11874-D2 head-of-line isolation, contention (workers 1 and 2), and recovery.
func TestRepoDependencyDeadLetterIsolationContentionAndRecoveryAgainstPostgres(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(fmt.Sprintf("workers_%d", workers), func(t *testing.T) {
			database, ctx := openRepoDependencyDeadLetterLiveDB(t)
			suffix := testSuffix(t)
			scopeA, genA, _ := refinalizeResetScope(t, ctx, database, suffix+"-a")
			scopeB, genB, _ := refinalizeResetScope(t, ctx, database, suffix+"-b")
			repoA := "repo:dl-live-a-" + suffix
			repoB := "repo:dl-live-b-" + suffix
			now := time.Now().UTC()

			// Seed 120 pending intents for repo A (exceeding BatchLimit=50)
			// ahead of 2 pending intents for healthy repo B.
			rows := make([]sharedintent.Row, 0, 122)
			for i := range 120 {
				rows = append(rows, sharedintent.Row{
					IntentID:         fmt.Sprintf("dl-a-%s-%03d", suffix, i),
					ProjectionDomain: reducercontract.DomainRepoDependency,
					PartitionKey:     fmt.Sprintf("dep:%s->target-%03d", repoA, i),
					ScopeID:          scopeA,
					AcceptanceUnitID: repoA,
					RepositoryID:     repoA,
					SourceRunID:      "repo_dependency:" + scopeA,
					GenerationID:     genA,
					CreatedAt:        now.Add(time.Duration(i) * time.Millisecond),
					Payload: map[string]any{
						"repo_id":           repoA,
						"target_repo_id":    fmt.Sprintf("repo:target-%03d", i),
						"relationship_type": "DEPENDS_ON",
						"evidence_source":   crossrepo.CrossRepoEvidenceSource,
					},
				})
			}
			for i := range 2 {
				rows = append(rows, sharedintent.Row{
					IntentID:         fmt.Sprintf("dl-b-%s-%02d", suffix, i),
					ProjectionDomain: reducercontract.DomainRepoDependency,
					PartitionKey:     fmt.Sprintf("dep:%s->target-%02d", repoB, i),
					ScopeID:          scopeB,
					AcceptanceUnitID: repoB,
					RepositoryID:     repoB,
					SourceRunID:      "repo_dependency:" + scopeB,
					GenerationID:     genB,
					CreatedAt:        now.Add(time.Duration(200+i) * time.Millisecond),
					Payload: map[string]any{
						"repo_id":           repoB,
						"target_repo_id":    fmt.Sprintf("repo:target-b-%02d", i),
						"relationship_type": "DEPENDS_ON",
						"evidence_source":   crossrepo.CrossRepoEvidenceSource,
					},
				})
			}
			if err := intentsstore.NewSharedIntentAcceptanceWriter(SQLDB{DB: database}).UpsertIntents(ctx, rows); err != nil {
				t.Fatalf("seed repo_dependency intents: %v", err)
			}

			queue := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "dl-live-"+suffix, time.Minute)
			intentA := runtime.ReducerIntent{
				ScopeID: scopeA, GenerationID: genA,
				Domain: reducer.DomainWorkloadMaterialization, EntityKey: repoA,
				Reason: reducerqueue.WorkloadMaterializationReplayReason, SourceSystem: "reducer",
			}
			if _, err := queue.Enqueue(ctx, []runtime.ReducerIntent{intentA}); err != nil {
				t.Fatalf("enqueue repo A workload item: %v", err)
			}
			workItemA := reducerqueue.ReducerWorkItemID(intentA)
			if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = $1`, workItemA); err != nil {
				t.Fatalf("mark repo A workload item dead_letter: %v", err)
			}

			writer := &causalFenceEdgeWriter{}
			runner := deadLetterLiveRunner(database, queue, writer, suffix, workers)

			phase1Start := time.Now()
			stop := startCausalFenceRunner(ctx, t, runner)
			waitForCausalFence(t, ctx, func() bool {
				if !sharedIntentCompleted(t, ctx, database, fmt.Sprintf("dl-b-%s-00", suffix)) ||
					!sharedIntentCompleted(t, ctx, database, fmt.Sprintf("dl-b-%s-01", suffix)) {
					return false
				}
				// Wait for the completing worker to exit WithAcceptanceUnit and
				// release its partition lease before stop() cancels runCtx; an
				// in-gate shutdown intentionally quarantines per evidence-5122.
				var held int
				err := database.QueryRowContext(ctx, `
					SELECT COUNT(*) FROM shared_projection_partition_leases
					WHERE projection_domain = $1 AND lease_owner IS NOT NULL AND lease_expires_at > clock_timestamp()
				`, reducercontract.DomainRepoDependency).Scan(&held)
				return err == nil && held == 0
			})
			stop()
			phase1Elapsed := time.Since(phase1Start)

			// Repo A must remain pending and no partition lease may stay quarantined.
			if sharedIntentCompleted(t, ctx, database, fmt.Sprintf("dl-a-%s-000", suffix)) {
				t.Fatal("dead-lettered repo A completed while workload_materialization was dead_letter")
			}
			var heldLeases int
			if err := database.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM shared_projection_partition_leases
				WHERE projection_domain = $1 AND lease_owner IS NOT NULL AND lease_expires_at > clock_timestamp()
			`, reducercontract.DomainRepoDependency).Scan(&heldLeases); err != nil {
				t.Fatalf("count held partition leases: %v", err)
			}
			if heldLeases != 0 {
				t.Fatalf("held partition leases after clean stop = %d, want 0 (no lease quarantine)", heldLeases)
			}

			// Operator replays repo A's dead-lettered workload item back to pending.
			if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'pending', visible_at = now() WHERE work_item_id = $1`, workItemA); err != nil {
				t.Fatalf("replay repo A workload item to pending: %v", err)
			}

			phase2Start := time.Now()
			stop = startCausalFenceRunner(ctx, t, runner)
			waitForCausalFence(t, ctx, func() bool {
				var pendingA int
				err := database.QueryRowContext(ctx, `
					SELECT COUNT(*) FROM shared_projection_intents
					WHERE acceptance_unit_id = $1 AND completed_at IS NULL
				`, repoA).Scan(&pendingA)
				return err == nil && pendingA == 0
			})
			stop()
			phase2Elapsed := time.Since(phase2Start)

			t.Logf("workers=%d: repo B isolated past 120 blocked rows (BatchLimit=50) in %s; repo A converged after dead_letter->pending replay in %s (writes=%d)",
				workers, phase1Elapsed.Round(time.Millisecond), phase2Elapsed.Round(time.Millisecond), writer.writeCount())
		})
	}
}

func deadLetterLiveRunner(
	database *sql.DB,
	queue reducerqueue.ReducerQueue,
	writer sharedintent.EdgeWriter,
	suffix string,
	workers int,
) *dependency.RepoDependencyProjectionRunner {
	store := intentsstore.NewSharedIntentStore(SQLDB{DB: database})
	return &dependency.RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              freshness.NewRepoDependencyAcceptanceUnitGate(SQLDB{DB: database}),
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: queue,
		WorkloadReadinessPrefetch:       pgphase.NewGraphProjectionReadinessPrefetch(SQLDB{DB: database}),
		AcceptedGen:                     liveness.NewAcceptedGenerationLookup(SQLDB{DB: database}),
		AcceptedGenPrefetch:             liveness.NewAcceptedGenerationPrefetch(SQLDB{DB: database}),
		GenerationFreshness:             NewGenerationFreshnessCheck(SQLDB{DB: database}),
		Config: dependency.RepoDependencyProjectionRunnerConfig{
			LeaseOwner:            "dl-live-runner-" + suffix,
			PollInterval:          50 * time.Millisecond,
			DeadLetterCooldown:    500 * time.Millisecond,
			LeaseTTL:              35 * time.Second,
			CycleTimeout:          2 * time.Second,
			GraphQuiescenceBudget: time.Millisecond,
			BatchLimit:            50,
			Workers:               workers,
		},
	}
}

func explainAnalyzeBuffers(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	return strings.Join(lines, "\n")
}
