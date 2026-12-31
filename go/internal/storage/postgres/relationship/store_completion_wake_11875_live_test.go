// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11875 completion-wake fingerprinted INNER JOIN isolation, brief jittered in-handler retry on 55P03/40P01, contention telemetry outcome, and 30m-bounded non-counting -> stale counting dead-letter transition on the full bootstrap schema; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// TestCompletionWakeConcurrentWorkloadOverlapAndUnfingerprintedLive proves
// #11875-D1 and #11875-D2 on live Postgres:
//   - An un-fingerprinted workload_materialization row held FOR UPDATE by
//     another transaction must NOT block or fail a completion wake over
//     overlapping repos (pre-fix LEFT JOIN blocked until 55P03).
//   - Concurrent ReopenDeployableUnitCorrelationsForRepos calls over
//     overlapping fingerprinted workload_materialization rows and
//     un-fingerprinted rows reopen only the fingerprinted overlapping rows
//     with zero 55P03/40P01 escapes.
//   - A momentary row lock held shorter than the in-handler jittered retry
//     window clears on retry, emitting outcome="contention" then "reopened".
//   - RunDeferredRelationshipMaintenance still reopens un-fingerprinted rows.
func TestCompletionWakeConcurrentWorkloadOverlapAndUnfingerprintedLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11875 completion wake proof")
	}
	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	w := seedFingerprintGateWorld(t, ctx, db)

	store := completionWakeStore(db)
	for i := range 3 {
		id := fmt.Sprintf("wl-fp-a-%d", i)
		claim := claimFingerprintGateItem(t, ctx, db, id, w.a.scopeID, w.a.genID,
			reducercontract.DomainWorkloadMaterialization, w.at)
		_, _, _, fp, err := store.GetFingerprintedResolvedRelationshipsForReposWithRestrictedFence(ctx, []string{"repo-a"})
		if err != nil {
			t.Fatalf("read fingerprint for %s: %v", id, err)
		}
		if err := store.RecordWorkloadMaterializationReopenFingerprint(ctx, claim.workItemID, claim.claimedAt, fp); err != nil {
			t.Fatalf("record fingerprint for %s: %v", id, err)
		}
		ackFingerprintGateItem(t, ctx, db, id, w.at)
	}
	wlCClaim := claimFingerprintGateItem(t, ctx, db, "wl-fp-c-0", w.c.scopeID, w.c.genID,
		reducercontract.DomainWorkloadMaterialization, w.at)
	_, _, _, fpC, err := store.GetFingerprintedResolvedRelationshipsForReposWithRestrictedFence(ctx, []string{"repo-c"})
	if err != nil {
		t.Fatalf("read fingerprint for wl-fp-c-0: %v", err)
	}
	if err := store.RecordWorkloadMaterializationReopenFingerprint(ctx, wlCClaim.workItemID, wlCClaim.claimedAt, fpC); err != nil {
		t.Fatalf("record fingerprint for wl-fp-c-0: %v", err)
	}
	ackFingerprintGateItem(t, ctx, db, "wl-fp-c-0", w.at)

	for i := range 4 {
		id := fmt.Sprintf("wl-unfp-%d", i)
		seedSucceededReopenWorkItem(t, ctx, db, id, w.c.scopeID, w.c.genID,
			string(reducercontract.DomainWorkloadMaterialization), w.at)
	}
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.b.genID, "repo-b-11875", "repo-a")

	// Hold FOR UPDATE on un-fingerprinted wl-unfp-0 throughout the concurrent
	// wakes: #11875-D1 INNER JOIN must never lock it.
	holder := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	holderTx, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	defer func() { _ = holderTx.Rollback() }()
	var held string
	if err := holderTx.QueryRowContext(ctx,
		`SELECT work_item_id FROM fact_work_items WHERE work_item_id = 'wl-unfp-0' FOR UPDATE`).Scan(&held); err != nil {
		t.Fatalf("lock wl-unfp-0: %v", err)
	}

	const workers = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		workerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		workerStore := completionWakeStore(workerDB)
		workerStore.completionWakeLockTimeout = 300 * time.Millisecond
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			if _, err := workerStore.ReopenDeployableUnitCorrelationsForRepos(
				ctx, []string{"repo-a", "repo-b-11875"},
			); err != nil {
				errs <- fmt.Errorf("worker %d: %w", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent completion wake failed: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}

	for i := range 3 {
		id := fmt.Sprintf("wl-fp-a-%d", i)
		if got := workItemStatus(t, ctx, db, id); got != "pending" {
			t.Errorf("%s status = %q, want pending", id, got)
		}
	}
	if got := workItemStatus(t, ctx, db, "duc-a"); got != "pending" {
		t.Errorf("duc-a status = %q, want pending", got)
	}
	if got := workItemStatus(t, ctx, db, "wl-fp-c-0"); got != "succeeded" {
		t.Errorf("wl-fp-c-0 (unrelated repo) status = %q, want succeeded", got)
	}
	for i := range 4 {
		id := fmt.Sprintf("wl-unfp-%d", i)
		if got := workItemStatus(t, ctx, db, id); got != "succeeded" {
			t.Errorf("%s (un-fingerprinted) status = %q, want succeeded", id, got)
		}
	}
	if err := holderTx.Commit(); err != nil {
		t.Fatalf("release holder tx: %v", err)
	}

	// Prove transient row-lock contention clears via the #11875-D2 in-handler
	// retry and records outcome="contention" followed by outcome="reopened".
	succeedFingerprintGateItem(t, ctx, db, "duc-a", w.a, []string{"repo-a"}, w.at.Add(time.Minute))
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.b.genID, "repo-b-11875-retry", "repo-a")

	transientHolder := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	transientTx, err := transientHolder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin transient holder: %v", err)
	}
	defer func() { _ = transientTx.Rollback() }()
	if err := transientTx.QueryRowContext(ctx,
		`SELECT work_item_id FROM fact_work_items WHERE work_item_id = 'duc-a' FOR UPDATE`).Scan(&held); err != nil {
		t.Fatalf("lock duc-a for transient contention: %v", err)
	}
	inst, reader := newDeltaUnionTestInstruments(t)
	retryStore := completionWakeStore(openReducerFairnessClaimerDB(t, ctx, targetDSN)).WithInstruments(inst)
	retryStore.completionWakeLockTimeout = 80 * time.Millisecond

	wakeDone := make(chan error, 1)
	go func() {
		_, err := retryStore.ReopenDeployableUnitCorrelationsForRepos(ctx, []string{"repo-a", "repo-b-11875-retry"})
		wakeDone <- err
	}()
	waitForCompletionWakeLockWaiter(t, ctx, db)
	// Hold long enough for attempt 1's 80ms lock_timeout to trip 55P03, then
	// release before attempt 2 runs after the 50-150ms jittered backoff.
	time.Sleep(110 * time.Millisecond)
	if err := transientTx.Commit(); err != nil {
		t.Fatalf("commit transient holder: %v", err)
	}
	if err := <-wakeDone; err != nil {
		t.Fatalf("wake behind brief transient lock = %v, want nil (cleared on in-handler retry)", err)
	}
	if got := workItemStatus(t, ctx, db, "duc-a"); got != "pending" {
		t.Fatalf("duc-a status after transient retry = %q, want pending", got)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "contention"); got < 1 {
		t.Errorf("completion_wake{contention} = %d, want >= 1", got)
	}
	if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "reopened"); got < 1 {
		t.Errorf("completion_wake{reopened} = %d, want >= 1", got)
	}

	// Un-fingerprinted rows are still recovered by RunDeferredRelationshipMaintenance.
	runFingerprintGatePass(t, ctx, db, w.at.Add(2*time.Minute))
	for i := range 4 {
		id := fmt.Sprintf("wl-unfp-%d", i)
		if got := workItemStatus(t, ctx, db, id); got != "pending" {
			t.Errorf("%s status after maintenance = %q, want pending", id, got)
		}
	}
}

type live11875EvidenceLoader struct{ facts []relationships.EvidenceFact }

func (l live11875EvidenceLoader) ListEvidenceFacts(context.Context, string) ([]relationships.EvidenceFact, error) {
	return l.facts, nil
}

type live11875IntentWriter struct{ store *RelationshipStore }

func (live11875IntentWriter) UpsertIntents(context.Context, []sharedintent.Row) error { return nil }

// TestCompletionWakeContentionBoundedNonCountingToStaleDeadLetterLive proves
// #11875-D2 end-to-end against live Postgres:
//   - Persistent 55P03 behind a held row lock exhausts the 2 short in-handler
//     retries, records outcome="contention", and returns
//     completion_wake_lock_contention (non-counting, ExpectedWait=true) with
//     a durable deferral marker.
//   - Repeated Fail/Claim cycles inside 30 minutes freeze AttemptCount at 1
//     even past MaxAttempts=3 and never dead-letter.
//   - Past 30 minutes the handler transitions to counting
//     completion_wake_lock_contention_stale (ExpectedWait=false), burning the
//     remaining budget and dead-lettering visibly at MaxAttempts=3.
func TestCompletionWakeContentionBoundedNonCountingToStaleDeadLetterLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11875 completion wake proof")
	}
	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	w := seedFingerprintGateWorld(t, ctx, db)

	// Hold FOR UPDATE on duc-a so every completion wake over repo-a hits real
	// Postgres SQLSTATE 55P03 after exhausting its 2 short in-handler retries.
	holder := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	holderTx, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	defer func() { _ = holderTx.Rollback() }()
	var held string
	if err := holderTx.QueryRowContext(ctx,
		`SELECT work_item_id FROM fact_work_items WHERE work_item_id = 'duc-a' FOR UPDATE`).Scan(&held); err != nil {
		t.Fatalf("lock duc-a: %v", err)
	}

	inst, reader := newDeltaUnionTestInstruments(t)
	relStore := completionWakeStore(openReducerFairnessClaimerDB(t, ctx, targetDSN)).WithInstruments(inst)
	relStore.completionWakeLockTimeout = 60 * time.Millisecond

	t0 := time.Now().UTC().Truncate(time.Second)
	queueClock := t0
	queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, "reducer-11875", time.Minute)
	queue.ClaimDomain = reducercontract.DomainDeploymentMapping
	queue.RetryDelay = 30 * time.Second
	queue.MaxAttempts = 3
	queue.Now = func() time.Time { return queueClock }

	if _, err := queue.Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID:      w.b.scopeID,
		GenerationID: w.b.genID,
		Domain:       reducercontract.DomainDeploymentMapping,
		EntityKey:    "repo:repo-b",
		Reason:       "11875_contention_proof",
		FactID:       "fact-11875",
		SourceSystem: "git",
	}}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	handlerClock := t0
	handler := crossrepo.CrossRepoRelationshipHandler{
		EvidenceLoader: live11875EvidenceLoader{
			facts: []relationships.EvidenceFact{{
				EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
				RelationshipType: relationships.RelDeploysFrom,
				SourceRepoID:     "repo-b-11875-dl",
				TargetRepoID:     "repo-a",
				Confidence:       0.99,
			}},
		},
		IntentWriter:    live11875IntentWriter{store: relStore},
		Persister:       relStore,
		CorrelationWake: relStore,
		Now:             func() time.Time { return handlerClock },
	}

	// Phase 1: four consecutive 55P03 deferrals inside the 30-minute window
	// (past MaxAttempts=3) must keep AttemptCount frozen at 1 and stay retrying.
	var latestIntent reducercontract.Intent
	for i := range 4 {
		intent, claimed, err := queue.Claim(ctx)
		if err != nil || !claimed {
			t.Fatalf("phase1 Claim #%d claimed=%v err=%v", i+1, claimed, err)
		}
		if intent.AttemptCount != 1 {
			t.Fatalf("phase1 Claim #%d AttemptCount = %d, want 1 (non-counting freeze)", i+1, intent.AttemptCount)
		}
		handlerClock = t0.Add(time.Duration(i*5) * time.Minute)
		_, resolveErr := handler.ResolveClaimed(ctx, intent)
		if resolveErr == nil {
			t.Fatalf("phase1 ResolveClaimed #%d = nil, want 55P03 contention error", i+1)
		}
		var pgErr *pgconn.PgError
		if !errors.As(resolveErr, &pgErr) || pgErr.Code != "55P03" {
			t.Fatalf("phase1 ResolveClaimed #%d missing 55P03 cause: %v", i+1, resolveErr)
		}
		if !reducercontract.IsRetryable(resolveErr) || !reducercontract.IsExpectedWait(resolveErr) {
			t.Fatalf("phase1 ResolveClaimed #%d retryable=%v expectedWait=%v, want true/true",
				i+1, reducercontract.IsRetryable(resolveErr), reducercontract.IsExpectedWait(resolveErr))
		}
		var classed interface{ FailureClass() string }
		if !errors.As(resolveErr, &classed) || classed.FailureClass() != crossrepo.CompletionWakeLockContentionFailureClass {
			t.Fatalf("phase1 ResolveClaimed #%d class = %v, want %q", i+1, resolveErr, crossrepo.CompletionWakeLockContentionFailureClass)
		}
		if err := queue.Fail(ctx, intent, resolveErr); err != nil {
			t.Fatalf("phase1 Fail #%d error = %v", i+1, err)
		}
		if got := workItemStatus(t, ctx, db, intent.IntentID); got != "retrying" {
			t.Fatalf("phase1 status #%d = %q, want retrying", i+1, got)
		}
		queueClock = queueClock.Add(2 * time.Minute)
		latestIntent = intent
	}

	// Verify contention metric incremented (at least 4 * 3 = 12 rolled-back tx attempts).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "contention"); got < 12 {
		t.Errorf("completion_wake{contention} = %d, want >= 12 (4 rounds * 3 attempts)", got)
	}

	// Phase 2: past 30 minutes, handler transitions to counting stale class,
	// burning attempts 2 and 3 and landing the row in dead_letter.
	handlerClock = t0.Add(31 * time.Minute)
	var finalClass string
	for step := 1; step <= 4; step++ {
		intent, claimed, err := queue.Claim(ctx)
		if err != nil || !claimed {
			t.Fatalf("phase2 Claim #%d claimed=%v err=%v", step, claimed, err)
		}
		if intent.Failure == nil || !strings.Contains(intent.Failure.Details, "completion-wake-contention-deferral: first-deferred-at=") {
			t.Fatalf("phase2 Claim #%d lost deferral marker: %+v", step, intent.Failure)
		}
		_, staleErr := handler.ResolveClaimed(ctx, intent)
		if staleErr == nil || !reducercontract.IsRetryable(staleErr) || reducercontract.IsExpectedWait(staleErr) {
			t.Fatalf("phase2 ResolveClaimed #%d want retryable non-expected-wait stale error, got %v", step, staleErr)
		}
		var classed interface{ FailureClass() string }
		if !errors.As(staleErr, &classed) || classed.FailureClass() != crossrepo.CompletionWakeLockContentionStaleFailureClass {
			t.Fatalf("phase2 ResolveClaimed #%d class = %v, want %q", step, staleErr, crossrepo.CompletionWakeLockContentionStaleFailureClass)
		}
		if err := queue.Fail(ctx, intent, staleErr); err != nil {
			t.Fatalf("phase2 Fail #%d error = %v", step, err)
		}
		status := workItemStatus(t, ctx, db, intent.IntentID)
		if status == "dead_letter" {
			if err := db.QueryRowContext(ctx,
				`SELECT failure_class FROM fact_work_items WHERE work_item_id = $1`, intent.IntentID,
			).Scan(&finalClass); err != nil {
				t.Fatalf("read final failure_class: %v", err)
			}
			break
		}
		if status != "retrying" {
			t.Fatalf("phase2 status #%d = %q, want retrying or dead_letter", step, status)
		}
		queueClock = queueClock.Add(5 * time.Minute)
	}
	if got := workItemStatus(t, ctx, db, latestIntent.IntentID); got != "dead_letter" {
		t.Fatalf("final status past 30m bound = %q, want dead_letter", got)
	}
	if finalClass != crossrepo.CompletionWakeLockContentionStaleFailureClass {
		t.Fatalf("dead_letter failure_class = %q, want %q", finalClass, crossrepo.CompletionWakeLockContentionStaleFailureClass)
	}
}

// ReplaceRepoDependencyGenerationIntents persists the replace's candidates
// and resolved rows through the real store, as the production writer does
// inside its transaction, and forwards its rows to UpsertIntents; this double
// does not model same-generation pruning.
func (w live11875IntentWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	resolved, err := persistReplaceResolutionLive(ctx, w.store, req)
	if err != nil {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, err
	}
	result := crossrepo.RepoDependencyGenerationReplaceResult{Resolved: resolved}
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return result, nil
	}
	return result, w.UpsertIntents(ctx, rows)
}
