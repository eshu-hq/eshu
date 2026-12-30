// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7584/#11942 activation obligation consumer with the production partition-scoped maintainer on the full bootstrap schema in an isolated disposable PostgreSQL schema: under Option 2A catalog churn and absent memo baseline, targeted maintenance completes immediately with zero catalog_changed or no_memo_baseline holds and stamps memos only for contributing partitions while stale siblings converge via the sharded backstop; a real repo_id collision loser retires inapplicable after one callback while the canonical active winner completes in one callback
//eshu:readiness:env ESHU_DEFERRED_PARTITION_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestActivationObligationRealCatalogChangeIsHeldThenCompletedLive (#7584,
// updated for #11942 Option 2A) drives the production partition-scoped
// maintainer under real catalog churn and absent memo baseline: a quiet
// generation of an existing repository is owed while a new repository scope is
// onboarded. Under Option 2A, targeted maintenance completes immediately without
// catalog_changed or no_memo_baseline holds, stamping memos only for
// contributing partitions; when a stable sibling holds a prior-catalog memo,
// the sharded backstop converges that stale sibling. The consumer itself never
// runs a whole-corpus pass.
func TestActivationObligationRealCatalogChangeIsHeldThenCompletedLive(t *testing.T) {
	for _, tc := range []struct {
		name              string
		stableRepo        bool
		runInitialPrepass bool
	}{
		{"catalog_changed", true, true},
		{"no_memo_baseline", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) { runRealCatalogChurnOption2A(t, tc.stableRepo, tc.runInitialPrepass) })
	}
}

func runRealCatalogChurnOption2A(t *testing.T, stableRepo, runInitialPrepass bool) {
	t.Helper()
	ctx, database := openActivationObligationProofDB(t, "activation_real_catalog")
	store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database})
	store.SkipRelationshipBackfill = true
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "7584-real-catalog-projector", time.Minute)
	activate := func(scopeID, generationID, repoID string, later time.Duration) {
		t.Helper()
		fact := testfixtures.ActivationRepositoryFact("fact-"+generationID, scopeID, generationID, repoID,
			"https://github.com/acme/"+repoID+".git")
		fact.ObservedAt = fact.ObservedAt.Add(later)
		commitActivationRepository(t, ctx, store, fact, repoID)
		work := claimActivationProjectorWork(t, ctx, queue, scopeID, generationID)
		if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
			t.Fatal(err)
		}
	}
	activate("git:catalog-x", "gen-x-1", "repo-x", 0)
	// A stable repository keeps an active memo across catalog churn so the
	// proof verifies targeted maintenance leaves untouched siblings stale until
	// the sharded backstop converges them.
	if stableRepo {
		activate("git:catalog-z", "gen-z-1", "repo-z", 0)
	}
	var siblingFPBefore string
	if runInitialPrepass {
		if err := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}).RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		if stableRepo {
			var ok bool
			siblingFPBefore, ok = memoFingerprintForPartition(t, ctx, database, "git:catalog-z", "gen-z-1")
			if !ok || siblingFPBefore == "" {
				t.Fatalf("expected baseline memo for git:catalog-z/gen-z-1 after prepass, got ok=%v fp=%q", ok, siblingFPBefore)
			}
		}
	}
	activate("git:catalog-x", "gen-x-2", "repo-x", time.Hour) // quiet generation, owed
	activate("git:catalog-y", "gen-y-1", "repo-y", time.Hour) // onboarding changes the catalog

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("real-catalog"))
	if err != nil {
		t.Fatal(err)
	}
	port := &countingRealMaintainer{inner: pgingestion.NewActivationMaintainer(pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}), nil, instruments)}
	runner := &obligation.Runner{
		Store:       activation.RunnerStore{Store: activation.NewStore(postgres.SQLDB{DB: database})},
		Maintainer:  port,
		Config:      obligation.Config{Owner: "7584-real-catalog-consumer", Lease: 500 * time.Millisecond},
		Instruments: instruments,
	}
	// Cycle 1 drains and completes all owed obligations immediately without
	// refusal holds; cycle 2 confirms no obligation is held or re-run.
	for i := 0; i < 2; i++ {
		if _, err := runner.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:catalog-x", "gen-x-2", "completed", 1)
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:catalog-y", "gen-y-1", "completed", 1)
	if got := port.calls.Load(); got != 2 {
		t.Fatalf("callbacks across consumer cycles = %d, want 2 (one per owed generation)", got)
	}
	rm := collectRealCatalogMetrics(t, ctx, reader)
	for _, reason := range []string{"catalog_changed", "no_memo_baseline", "closure_too_deep", "maintenance"} {
		if got := counterValue(rm, "eshu_dp_activation_obligation_failures_total", "reason", reason); got != 0 {
			t.Fatalf("%s failures = %d, want 0", reason, got)
		}
	}
	wantCompleted := int64(2)
	if stableRepo && runInitialPrepass {
		// git:catalog-z/gen-z-1 also had an open obligation whose phase was
		// already published by the initial prepass, so Finalize completes it
		// directly without invoking MaintainActivation.
		wantCompleted = 3
	}
	if got := counterValue(rm, "eshu_dp_activation_obligation_finalize_total", "outcome", "completed"); got != wantCompleted {
		t.Fatalf("finalize completed = %d, want %d", got, wantCompleted)
	}
	if got := histogramCount(rm, "eshu_dp_deferred_backfill_duration_seconds", ""); got != 0 {
		t.Fatalf("whole-corpus passes on the consumer's instruments = %d, want 0", got)
	}
	if got := histogramCount(rm, "eshu_dp_deferred_backfill_targeted_duration_seconds", "completed"); got != 2 {
		t.Fatalf("targeted completed passes = %d, want 2", got)
	}
	for _, refused := range []string{"catalog_changed", "no_memo_baseline"} {
		if got := histogramCount(rm, "eshu_dp_deferred_backfill_targeted_duration_seconds", refused); got != 0 {
			t.Fatalf("targeted %s refused passes = %d, want 0", refused, got)
		}
	}
	if got := counterValue(rm, "eshu_dp_deferred_backfill_targeted_outcomes_total", "outcome", "published"); got != 2 {
		t.Fatalf("targeted published outcomes = %d, want 2", got)
	}

	fpX, okX := memoFingerprintForPartition(t, ctx, database, "git:catalog-x", "gen-x-2")
	fpY, okY := memoFingerprintForPartition(t, ctx, database, "git:catalog-y", "gen-y-1")
	if !okX || !okY || fpX == "" || fpX != fpY {
		t.Fatalf("contributing partition memos = (x:%v/%q, y:%v/%q), want matching non-empty fingerprints", okX, fpX, okY, fpY)
	}
	if _, okSuperseded := memoFingerprintForPartition(t, ctx, database, "git:catalog-x", "gen-x-1"); !runInitialPrepass && okSuperseded {
		t.Fatal("superseded gen-x-1 unexpectedly received a memo without a prepass")
	}
	if stableRepo {
		if fpX == siblingFPBefore {
			t.Fatalf("expected catalog fingerprint change after onboarding, still %q", fpX)
		}
		siblingFPNow, okZ := memoFingerprintForPartition(t, ctx, database, "git:catalog-z", "gen-z-1")
		if !okZ || siblingFPNow != siblingFPBefore {
			t.Fatalf("untouched sibling git:catalog-z/gen-z-1 memo = (%v, %q), want unchanged %q before backstop", okZ, siblingFPNow, siblingFPBefore)
		}
		backstopRunner := &backstop.Runner{
			Store:      pgrel.NewRelationshipBackstopStore(postgres.SQLDB{DB: database}, nil, nil),
			LeaseStore: intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: database}),
			Config:     backstop.Config{Owner: "7584-real-catalog-backstop", ShardCount: 4, WindowLimit: 64, Workers: 2, LeaseTTL: time.Minute},
		}
		if err := backstopRunner.RunOnce(ctx); err != nil {
			t.Fatalf("backstop RunOnce: %v", err)
		}
		siblingFPAfter, okZAfter := memoFingerprintForPartition(t, ctx, database, "git:catalog-z", "gen-z-1")
		if !okZAfter || siblingFPAfter != fpX {
			t.Fatalf("sibling git:catalog-z/gen-z-1 memo after backstop = (%v, %q), want converged %q", okZAfter, siblingFPAfter, fpX)
		}
	}
}

func memoFingerprintForPartition(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) (string, bool) {
	t.Helper()
	var fp string
	err := database.QueryRowContext(ctx,
		`SELECT catalog_fingerprint FROM deferred_backfill_partition_memo WHERE scope_id = $1 AND generation_id = $2`,
		scopeID, generationID,
	).Scan(&fp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read memo fingerprint for %s/%s: %v", scopeID, generationID, err)
	}
	return fp, true
}

type countingRealMaintainer struct {
	inner  obligation.Maintainer
	calls  atomic.Int32
	mu     sync.Mutex
	perGen map[string]int
}

func (c *countingRealMaintainer) MaintainActivation(ctx context.Context, work obligation.Obligation) error {
	c.calls.Add(1)
	c.mu.Lock()
	if c.perGen == nil {
		c.perGen = map[string]int{}
	}
	c.perGen[work.GenerationID]++
	c.mu.Unlock()
	return c.inner.MaintainActivation(ctx, work)
}

func (c *countingRealMaintainer) callsFor(generationID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.perGen[generationID]
}

func collectRealCatalogMetrics(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	return rm
}

// TestActivationObligationRealCollisionLoserIsInapplicableLive: two
// repository scopes share one repo_id. The production maintainer runs the
// partition-scoped pass for the loser's obligation, the pass classifies it
// inapplicable (`TargetedMaintenanceInapplicable`), and the consumer retires it
// after exactly one callback without reclaiming it; the canonical active winner
// completes in one callback immediately (not held for `no_memo_baseline`).
func TestActivationObligationRealCollisionLoserIsInapplicableLive(t *testing.T) {
	ctx, database := openActivationObligationProofDB(t, "activation_real_collision")
	store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database})
	store.SkipRelationshipBackfill = true
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "7584-real-collision-projector", time.Minute)
	for _, r := range []struct {
		scope, generation string
		later             time.Duration
	}{{"git:real-loser", "gen-real-loser", 0}, {"git:real-winner", "gen-real-winner", time.Hour}} {
		fact := testfixtures.ActivationRepositoryFact("fact-"+r.generation, r.scope, r.generation,
			"repo-real-shared", "https://github.com/acme/real-shared.git")
		fact.ObservedAt = fact.ObservedAt.Add(r.later)
		commitActivationRepository(t, ctx, store, fact, "repo-real-shared")
		work := claimActivationProjectorWork(t, ctx, queue, r.scope, r.generation)
		if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
			t.Fatal(err)
		}
	}
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("real-collision"))
	if err != nil {
		t.Fatal(err)
	}
	port := &countingRealMaintainer{inner: pgingestion.NewActivationMaintainer(pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}), nil, instruments)}
	runner := &obligation.Runner{
		Store:       activation.RunnerStore{Store: activation.NewStore(postgres.SQLDB{DB: database})},
		Maintainer:  port,
		Config:      obligation.Config{Owner: "7584-real-collision-consumer", Lease: 300 * time.Millisecond},
		Instruments: instruments,
	}
	// RunOnce drains pending obligations: loser retires inapplicable and the
	// canonical active winner completes immediately without a no_memo_baseline hold.
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:real-loser", "gen-real-loser", "inapplicable", 1)
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:real-winner", "gen-real-winner", "completed", 1)
	if got := port.callsFor("gen-real-loser"); got != 1 {
		t.Fatalf("callbacks for the collision loser = %d, want 1", got)
	}
	if got := port.callsFor("gen-real-winner"); got != 1 {
		t.Fatalf("callbacks for the canonical active winner = %d, want 1", got)
	}
	time.Sleep(450 * time.Millisecond)
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:real-loser", "gen-real-loser", "inapplicable", 1)
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:real-winner", "gen-real-winner", "completed", 1)
	if got := port.callsFor("gen-real-loser"); got != 1 {
		t.Fatalf("callbacks for the collision loser after the lease = %d, want still 1", got)
	}
	if got := port.callsFor("gen-real-winner"); got != 1 {
		t.Fatalf("callbacks for the canonical active winner after the lease = %d, want still 1", got)
	}
	rm := collectRealCatalogMetrics(t, ctx, reader)
	if got := counterValue(rm, "eshu_dp_deferred_backfill_targeted_outcomes_total", "outcome", "inapplicable"); got != 1 {
		t.Fatalf("targeted inapplicable outcomes = %d, want 1", got)
	}
	if got := counterValue(rm, "eshu_dp_deferred_backfill_targeted_outcomes_total", "outcome", "published"); got != 1 {
		t.Fatalf("targeted published outcomes = %d, want 1", got)
	}
	if got := counterValue(rm, "eshu_dp_activation_obligation_failures_total", "reason", "no_memo_baseline"); got != 0 {
		t.Fatalf("no_memo_baseline holds = %d, want 0", got)
	}
}

// TestActivationObligationBlockedMaintenanceIsCancelledBeforeTheLeaseLive:
// a maintenance callback that blocks is cancelled before the lease
// ends; nothing completes, the obligation stays leased to the first owner
// until expiry, and then another claimer reclaims it with a higher token.
func TestActivationObligationBlockedMaintenanceIsCancelledBeforeTheLeaseLive(t *testing.T) {
	ctx, database := openActivationObligationProofDB(t, "activation_blocked_maintenance")
	store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database})
	store.SkipRelationshipBackfill = true
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "7584-blocked-projector", time.Minute)
	commitActivationRepository(t, ctx, store, testfixtures.ActivationRepositoryFact("fact-blocked", "git:blocked", "gen-blocked",
		"repo-blocked", "https://github.com/acme/blocked.git"), "repo-blocked")
	work := claimActivationProjectorWork(t, ctx, queue, "git:blocked", "gen-blocked")
	if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
		t.Fatal(err)
	}
	var cancelledBy error
	blocked := &countingActivationMaintainer{decide: func(ctx context.Context, _ obligation.Obligation) error {
		<-ctx.Done()
		cancelledBy = ctx.Err()
		return ctx.Err()
	}}
	runner := newLiveActivationRunner(database, blocked, time.Second)
	started := time.Now()
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second || !errors.Is(cancelledBy, context.DeadlineExceeded) {
		t.Fatalf("blocked callback ended after %s with %v, want cancelled by its deadline before the 1 s lease", elapsed, cancelledBy)
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:blocked", "gen-blocked", "leased", 1)
	time.Sleep(time.Second) // past the lease on any clock
	reclaimed, err := activation.NewStore(postgres.SQLDB{DB: database}).Claim(ctx, "7584-second-claimer", time.Minute)
	if err != nil || reclaimed == nil || reclaimed.GenerationID != "gen-blocked" || reclaimed.LeaseToken != 2 {
		t.Fatalf("second claimer = %+v err=%v, want gen-blocked with token 2", reclaimed, err)
	}
}
