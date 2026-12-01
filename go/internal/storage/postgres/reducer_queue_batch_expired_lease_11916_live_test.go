// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11916 disposable PostgreSQL 18 proof that ClaimBatch live_fence_keys fences expired claimed/running holders (including unready and cross-domain holders) without tripping 23505 while allowing ready expired holders to reclaim themselves, and that SupersedeStaleReducerGenerations terminalizes expired claimed/running rows on superseded generations and deletes their fact_work_item_leases rows while sparing live leases and honoring EvalPlanQual rechecks; isolated schemas; under 1 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func seedLease11916Row(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID, scopeID, conflictDomain string,
	conflictKey any,
	owner string,
	claimUntil, lastAttemptAt time.Time,
) {
	t.Helper()
	mustExecGateArgs(t, ctx, db, `
INSERT INTO fact_work_item_leases (
    work_item_id, stage, scope_id, conflict_domain, conflict_key,
    lease_owner, claim_until, last_attempt_at
) VALUES ($1, 'reducer', $2, $3, $4, $5, $6, $7)
ON CONFLICT (work_item_id) DO UPDATE SET
    lease_owner = EXCLUDED.lease_owner,
    claim_until = EXCLUDED.claim_until,
    last_attempt_at = EXCLUDED.last_attempt_at`,
		workItemID, scopeID, conflictDomain, conflictKey, owner, claimUntil, lastAttemptAt)
}

func seedClaimed11916Item(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	item reducerFairnessWorkItem,
	status, owner string,
	claimUntil, lastAttemptAt time.Time,
) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, item)
	mustExecGateArgs(t, ctx, db, `
UPDATE fact_work_items
SET status = $2, lease_owner = $3, claim_until = $4, last_attempt_at = $5
WHERE work_item_id = $1`,
		item.workItemID, status, owner, claimUntil, lastAttemptAt)
	var ckey any
	if item.conflictKey != "" {
		ckey = item.conflictKey
	}
	seedLease11916Row(t, ctx, db, item.workItemID, item.scopeID, item.conflictDomain, ckey, owner, claimUntil, lastAttemptAt)
}

func countLeaseMirrorRows11916(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_work_item_leases WHERE work_item_id = $1`, workItemID).Scan(&n); err != nil {
		t.Fatalf("count fact_work_item_leases for %q: %v", workItemID, err)
	}
	return n
}

func newTracked11916Queue(
	t *testing.T,
	db *sql.DB,
	owner string,
	now time.Time,
	domains ...reducercontract.Domain,
) (ReducerQueue, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("11916-proof"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}
	return ReducerQueue{
		database:      SQLDB{DB: db},
		LeaseOwner:    owner,
		LeaseDuration: time.Hour,
		ClaimDomains:  domains,
		Instruments:   instruments,
		Now:           func() time.Time { return now },
	}, reader
}

// TestBatchClaimExpiredUnreadyHolderFencesSiblingNo23505Live proves #11916
// Defect 1A on real PostgreSQL 18:
//   - an expired claimed aws_cloud_image_materialization row missing its
//     canonical_nodes_committed phase fails readiness_ok so it leaves reps_ranked;
//   - live_fence_keys must still fence its (conflict_domain, ckey) against any
//     other ready pending sibling so ClaimBatch never trips 23505 on
//     fact_work_items_reducer_live_lease_uniq and never livelocks unrelated work;
//   - a domain-filtered ClaimBatch is likewise fenced by an expired claimed
//     holder in another domain on the same conflict key;
//   - a ready expired claimed row is NOT self-fenced and still reclaims cleanly.
func TestBatchClaimExpiredUnreadyHolderFencesSiblingNo23505Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 expired-lease batch claim proof")
	}

	ctx := context.Background()
	db := openReducerFairnessDB(t, ctx, dsn)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	claimAt := now.Add(30 * time.Minute)
	expiredAt := now.Add(10 * time.Minute)

	scopeAWS := "scope-11916-aws"
	seedGateScope(t, ctx, db, scopeAWS, "gen-11916-aws-1", now)

	// 1. Expired claimed aws_cloud_image_materialization row missing readiness.
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-expired-unready-img",
		scopeID:        scopeAWS,
		generationID:   "gen-11916-aws-1",
		domain:         string(reducer.DomainAWSCloudImageMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeAWS,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-5 * time.Minute),
	}, "claimed", "dead-worker-1", expiredAt, now)

	// 2. Ready pending sibling on the exact same (conflict_domain='scope', ckey=scopeAWS).
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-ready-sibling",
		scopeID:        scopeAWS,
		generationID:   "gen-11916-aws-1",
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeAWS,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-4 * time.Minute),
	})

	// 3. Unrelated ready pending workload_materialization row on a disjoint key.
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-unrelated-wm",
		scopeID:        scopeAWS,
		generationID:   "gen-11916-aws-1",
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainPlatformGraph,
		conflictKey:    "unrelated-wm-key-11916",
		sourceSystem:   "aws",
		updatedAt:      now.Add(-3 * time.Minute),
	})

	funnel := queryBatchFunnelCounts(t, ctx, db, claimAt, nil, false)
	queue, reader := newTracked11916Queue(t, db, "general-lane-worker", claimAt)
	intents, err := queue.ClaimBatch(ctx, 8)
	if err != nil {
		t.Fatalf("ClaimBatch() error = %v", err)
	}
	if mainConflicts := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "main"); mainConflicts != 0 {
		t.Fatalf("ClaimBatch triggered %d main 23505 live-lease conflicts (claimed=%d), want 0", mainConflicts, len(intents))
	}
	if mirrorConflicts := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "mirror"); mirrorConflicts != 0 {
		t.Fatalf("ClaimBatch triggered %d mirror 23505 live-lease conflicts, want 0", mirrorConflicts)
	}
	assertClaimedIDs(t, intents, "wi-11916-unrelated-wm")
	if funnel.representatives != 1 || funnel.preFence-funnel.representatives != 1 {
		t.Fatalf("funnel = %+v, want representatives=1 and live_lease_fence=1", funnel)
	}
	if got := staleGateRowStatus(t, ctx, db, "wi-11916-ready-sibling"); got != "pending" {
		t.Fatalf("sibling status = %q, want pending (fenced behind expired unready holder)", got)
	}
	if got := staleGateRowStatus(t, ctx, db, "wi-11916-expired-unready-img"); got != "claimed" {
		t.Fatalf("expired unready holder status = %q, want claimed (untouched)", got)
	}

	// Domain-filtered variant: expired READY holder in supply_chain_impact must
	// still fence a pending deployment_mapping sibling when ClaimBatch filters
	// to deployment_mapping only.
	scopeCross := "scope-11916-cross-domain"
	seedGateScope(t, ctx, db, scopeCross, "gen-11916-cross-1", now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-cross-expired-sci",
		scopeID:        scopeCross,
		generationID:   "gen-11916-cross-1",
		domain:         string(reducer.DomainSupplyChainImpact),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    "shared-cross-key-11916",
		sourceSystem:   "git",
		updatedAt:      now.Add(-2 * time.Minute),
	}, "running", "dead-worker-2", expiredAt, now)
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-cross-fenced-dm",
		scopeID:        scopeCross,
		generationID:   "gen-11916-cross-1",
		domain:         string(reducer.DomainDeploymentMapping),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    "shared-cross-key-11916",
		sourceSystem:   "git",
		updatedAt:      now.Add(-time.Minute),
	})
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-cross-free-dm",
		scopeID:        scopeCross,
		generationID:   "gen-11916-cross-1",
		domain:         string(reducer.DomainDeploymentMapping),
		conflictDomain: reducerConflictDomainPlatformGraph,
		conflictKey:    "free-dm-key-11916",
		sourceSystem:   "git",
		updatedAt:      now,
	})

	dmQueue, dmReader := newTracked11916Queue(t, db, "dm-lane-worker", claimAt, reducer.DomainDeploymentMapping)
	dmIntents, err := dmQueue.ClaimBatch(ctx, 8)
	if err != nil {
		t.Fatalf("domain-filtered ClaimBatch() error = %v", err)
	}
	if conflicts := liveLeaseConflictCounterSum(t, ctx, dmReader, "batch", "main"); conflicts != 0 {
		t.Fatalf("domain-filtered ClaimBatch triggered %d main 23505 conflicts, want 0", conflicts)
	}
	assertClaimedIDs(t, dmIntents, "wi-11916-cross-free-dm")

	// Ready expired holder itself is NOT self-fenced and still reclaims cleanly.
	sciQueue, sciReader := newTracked11916Queue(t, db, "sci-reclaimer", claimAt, reducer.DomainSupplyChainImpact)
	sciIntents, err := sciQueue.ClaimBatch(ctx, 8)
	if err != nil {
		t.Fatalf("reclaim ClaimBatch() error = %v", err)
	}
	if conflicts := liveLeaseConflictCounterSum(t, ctx, sciReader, "batch", "main"); conflicts != 0 {
		t.Fatalf("reclaim ClaimBatch triggered %d main 23505 conflicts, want 0", conflicts)
	}
	assertClaimedIDs(t, sciIntents, "wi-11916-cross-expired-sci")
	var reclaimedOwner string
	if err := db.QueryRowContext(ctx,
		`SELECT lease_owner FROM fact_work_items WHERE work_item_id = 'wi-11916-cross-expired-sci'`).Scan(&reclaimedOwner); err != nil {
		t.Fatalf("read reclaimed lease_owner: %v", err)
	}
	if reclaimedOwner != "sci-reclaimer" {
		t.Fatalf("reclaimed lease_owner = %q, want sci-reclaimer", reclaimedOwner)
	}
}

// TestSupersedeSweepClearsExpiredClaimedAndProtectsLiveLeases11916Live proves
// #11916 Defect 1B on real PostgreSQL 18:
//   - an expired claimed unready row on an older superseded generation (and an
//     expired running row on a retired NULL-active superseded scope) are
//     terminalized to 'superseded', have lease_owner/claim_until cleared, and
//     have their fact_work_item_leases rows deleted in the same statement,
//     unblocking the active-generation sibling on the same conflict key;
//   - a LIVE (claim_until > now) claimed or running row on a superseded
//     generation is NEVER touched and keeps its fact_work_item_leases row;
//   - EvalPlanQual recheck protects a row that a concurrent claimer renews
//     between snapshot and lock.
func TestSupersedeSweepClearsExpiredClaimedAndProtectsLiveLeases11916Live(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11916 supersede sweep proof")
	}

	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	sweepAt := now.Add(30 * time.Minute)
	expiredAt := now.Add(10 * time.Minute)
	liveUntil := sweepAt.Add(time.Hour)

	scopeStale := "scope-11916-stale"
	seedStaleGateScope(t, ctx, db, scopeStale, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-stale-expired-img",
		scopeID:        scopeStale,
		generationID:   "gen-old-" + scopeStale,
		domain:         string(reducer.DomainAWSCloudImageMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeStale,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-2 * time.Hour),
	}, "claimed", "dead-stale-owner", expiredAt, now.Add(-time.Hour))
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-active-sibling",
		scopeID:        scopeStale,
		generationID:   "gen-active-" + scopeStale,
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeStale,
		sourceSystem:   "aws",
		updatedAt:      now,
	})

	scopeRetired := "scope-11916-retired"
	seedNullActiveScope(t, ctx, db, scopeRetired, "", "gen-ret-11916", "superseded", now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-retired-expired-run",
		scopeID:        scopeRetired,
		generationID:   "gen-ret-11916",
		domain:         string(reducer.DomainAWSCloudImageMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeRetired,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-2 * time.Hour),
	}, "running", "dead-retired-owner", expiredAt, now.Add(-time.Hour))

	// NULL claim_until expired-hold arm on a superseded generation with active sibling.
	scopeNullClock := "scope-11916-null-clock"
	seedStaleGateScope(t, ctx, db, scopeNullClock, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-stale-null-clock",
		scopeID:        scopeNullClock,
		generationID:   "gen-old-" + scopeNullClock,
		domain:         string(reducer.DomainAWSCloudImageMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeNullClock,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-2 * time.Hour),
	}, "claimed", "dead-null-clock-owner", expiredAt, now.Add(-time.Hour))
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET claim_until = NULL WHERE work_item_id = 'wi-11916-stale-null-clock'`); err != nil {
		t.Fatalf("clear claim_until on null-clock hold: %v", err)
	}
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-null-clock-sibling",
		scopeID:        scopeNullClock,
		generationID:   "gen-active-" + scopeNullClock,
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeNullClock,
		sourceSystem:   "aws",
		updatedAt:      now,
	})

	scopeLive := "scope-11916-live-stale"
	seedStaleGateScope(t, ctx, db, scopeLive, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-live-claimed",
		scopeID:        scopeLive,
		generationID:   "gen-old-" + scopeLive,
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    "live-key-1",
		sourceSystem:   "aws",
		updatedAt:      now.Add(-time.Hour),
	}, "claimed", "live-owner-1", liveUntil, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-live-running",
		scopeID:        scopeLive,
		generationID:   "gen-old-" + scopeLive,
		domain:         string(reducer.DomainWorkloadMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    "live-key-2",
		sourceSystem:   "aws",
		updatedAt:      now.Add(-time.Hour),
	}, "running", "live-owner-2", liveUntil, now)

	queue, reader := newTracked11916Queue(t, db, "sweep-claimer", sweepAt)
	preBatch, err := queue.ClaimBatch(ctx, 8)
	if err != nil {
		t.Fatalf("pre-sweep ClaimBatch: %v", err)
	}
	if len(preBatch) != 0 {
		t.Fatalf("pre-sweep ClaimBatch = %v, want empty while expired stale holder occupies key", intentIDSet(preBatch))
	}
	if conflicts := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "main"); conflicts != 0 {
		t.Fatalf("pre-sweep ClaimBatch triggered %d main 23505 conflicts, want 0", conflicts)
	}

	swept, err := queue.SupersedeStaleReducerGenerations(ctx, 100)
	if err != nil {
		t.Fatalf("SupersedeStaleReducerGenerations: %v", err)
	}
	if swept != 3 {
		t.Fatalf("SupersedeStaleReducerGenerations = %d, want 3 (expired, retired, and NULL claim_until stale rows)", swept)
	}

	for _, id := range []string{"wi-11916-stale-expired-img", "wi-11916-retired-expired-run", "wi-11916-stale-null-clock"} {
		var status string
		var owner sql.NullString
		var until sql.NullTime
		if err := db.QueryRowContext(ctx,
			`SELECT status, lease_owner, claim_until FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &owner, &until); err != nil {
			t.Fatalf("read swept row %q: %v", id, err)
		}
		if status != "superseded" || owner.Valid || until.Valid {
			t.Fatalf("swept row %q = (status=%q owner=%v until=%v), want (superseded, NULL, NULL)", id, status, owner, until)
		}
		if n := countLeaseMirrorRows11916(t, ctx, db, id); n != 0 {
			t.Fatalf("swept row %q still has %d fact_work_item_leases row(s), want 0", id, n)
		}
	}

	for id, want := range map[string]struct{ status, owner string }{
		"wi-11916-live-claimed": {"claimed", "live-owner-1"},
		"wi-11916-live-running": {"running", "live-owner-2"},
	} {
		var status, owner string
		if err := db.QueryRowContext(ctx,
			`SELECT status, COALESCE(lease_owner, '') FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &owner); err != nil {
			t.Fatalf("read live row %q: %v", id, err)
		}
		if status != want.status || owner != want.owner {
			t.Fatalf("live row %q mutated to (status=%q, owner=%q), want (%q, %q)", id, status, owner, want.status, want.owner)
		}
		if n := countLeaseMirrorRows11916(t, ctx, db, id); n != 1 {
			t.Fatalf("live row %q fact_work_item_leases count = %d, want 1", id, n)
		}
	}

	postBatch, err := queue.ClaimBatch(ctx, 8)
	if err != nil {
		t.Fatalf("post-sweep ClaimBatch: %v", err)
	}
	assertClaimedIDs(t, postBatch, "wi-11916-active-sibling", "wi-11916-null-clock-sibling")
	if n := countLeaseMirrorRows11916(t, ctx, db, "wi-11916-active-sibling"); n != 1 {
		t.Fatalf("claimed active sibling lease mirror count = %d, want 1", n)
	}
	if n := countLeaseMirrorRows11916(t, ctx, db, "wi-11916-null-clock-sibling"); n != 1 {
		t.Fatalf("claimed null-clock sibling lease mirror count = %d, want 1", n)
	}

	// EvalPlanQual proof: concurrent lease renewal wins over the blocking sweep.
	scopeEPQ := "scope-11916-epq"
	seedStaleGateScope(t, ctx, db, scopeEPQ, now)
	seedClaimed11916Item(t, ctx, db, reducerFairnessWorkItem{
		workItemID:     "wi-11916-epq-renew",
		scopeID:        scopeEPQ,
		generationID:   "gen-old-" + scopeEPQ,
		domain:         string(reducer.DomainAWSCloudImageMaterialization),
		conflictDomain: reducerConflictDomainScope,
		conflictKey:    scopeEPQ,
		sourceSystem:   "aws",
		updatedAt:      now.Add(-2 * time.Hour),
	}, "claimed", "old-owner", expiredAt, now.Add(-time.Hour))

	tx1, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx1: %v", err)
	}
	defer func() { _ = tx1.Rollback() }()
	if _, err := tx1.ExecContext(ctx,
		`UPDATE fact_work_items SET lease_owner = 'renewed-owner', claim_until = $2 WHERE work_item_id = $1`,
		"wi-11916-epq-renew", liveUntil); err != nil {
		t.Fatalf("tx1 renew: %v", err)
	}

	db2 := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	sweepDone := make(chan error, 1)
	go func() {
		blockingSweep := "WITH " + reducerClaimReadinessRequirementsCTE() + "," +
			supersedeInactiveReducerGenerationsCTE +
			"SELECT count(*) FROM superseded_stale_reducer_generations"
		var n int
		sweepDone <- db2.QueryRowContext(ctx, blockingSweep, sweepAt, nil).Scan(&n)
	}()
	select {
	case err := <-sweepDone:
		t.Fatalf("blocking sweep finished before tx1 commit: err=%v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("tx1 commit: %v", err)
	}
	if err := <-sweepDone; err != nil {
		t.Fatalf("blocking sweep: %v", err)
	}
	if got := staleGateRowStatus(t, ctx, db, "wi-11916-epq-renew"); got != "claimed" {
		t.Fatalf("EPQ-renewed row status = %q, want claimed", got)
	}
	if n := countLeaseMirrorRows11916(t, ctx, db, "wi-11916-epq-renew"); n != 1 {
		t.Fatalf("EPQ-renewed row lease mirror count = %d, want 1", n)
	}
}
