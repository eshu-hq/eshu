// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

type compositionRedriveSpyWriter struct {
	written      []map[string]any
	retractCalls int
}

func (s *compositionRedriveSpyWriter) WriteCrossplaneSatisfiedByEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	s.written = append([]map[string]any(nil), rows...)
	return nil
}

func (s *compositionRedriveSpyWriter) RetractCrossplaneSatisfiedByEdges(context.Context, []string, string, string) error {
	s.retractCalls++
	s.written = nil
	return nil
}

type countingReplayer struct {
	inner crossplanestore.CrossplaneRedriveIntentReplayer
	calls []string
	fail  bool
}

func (r *countingReplayer) ReplayCrossplaneSatisfiedByMaterialization(ctx context.Context, scopeID, genID string) (bool, error) {
	r.calls = append(r.calls, scopeID+"@"+genID)
	if r.fail {
		return false, errors.New("injected replay failure")
	}
	return r.inner.ReplayCrossplaneSatisfiedByMaterialization(ctx, scopeID, genID)
}

func seedCrossplaneCompositionScope(
	ctx context.Context, t *testing.T, conn crossplaneRedriveExecer,
	scopeID, generationID, compUID, group, compositeKind string, now time.Time,
) {
	t.Helper()
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1,'repository','git',$1,'git','p1',$2,$2,'active',$3,'{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id
	`, scopeID, now, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		UPDATE scope_generations SET status = 'superseded'
		WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'
	`, scopeID, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1,$2,'sync',$3,$3,'active',$3,'{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING
	`, generationID, scopeID, now)
	factID := "fact-comp-" + generationID + "-" + compUID
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1,$2,$3,'content_entity',fact_domain_family('content_entity'),$1,'git',$1,$4,$4,FALSE,
			jsonb_build_object('entity_type','CrossplaneComposition','entity_id',$5::text,'relative_path','compositions/comp.yaml',
				'entity_metadata',jsonb_build_object('composite_api_version',$6::text || '/v1alpha1','composite_kind',$7::text)))
		ON CONFLICT (domain_family, fact_id) DO NOTHING
	`, factID, scopeID, generationID, now, compUID, group, compositeKind)
}

func seedCrossplaneCompositeXRD(
	ctx context.Context, t *testing.T, conn crossplaneRedriveExecer,
	scopeID, generationID, xrdUID, group, compositeKind, claimKind string, now time.Time,
) {
	t.Helper()
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1,'repository','git',$1,'git','p1',$2,$2,'active',$3,'{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id
	`, scopeID, now, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		UPDATE scope_generations SET status = 'superseded'
		WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'
	`, scopeID, generationID)
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1,$2,'sync',$3,$3,'active',$3,'{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING
	`, generationID, scopeID, now)
	factID := "fact-xrd-" + generationID + "-" + xrdUID
	crossplaneRedriveMustExec(ctx, t, conn, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1,$2,$3,'content_entity',fact_domain_family('content_entity'),$1,'git',$1,$4,$4,FALSE,
			jsonb_build_object('entity_type','CrossplaneXRD','entity_id',$5::text,'relative_path','apis/xrd.yaml',
				'entity_metadata',jsonb_build_object('group',$6::text,'kind',$7::text,'claim_kind',$8::text)))
		ON CONFLICT (domain_family, fact_id) DO NOTHING
	`, factID, scopeID, generationID, now, xrdUID, group, compositeKind, claimKind)
}

func readConfirmedXRDUID(ctx context.Context, t *testing.T, database *sql.DB, scopeID, group, kind string) string {
	t.Helper()
	var uid string
	if err := database.QueryRowContext(ctx,
		`SELECT confirmed_xrd_uid FROM crossplane_composition_targets WHERE scope_id = $1 AND composite_group = $2 AND composite_kind = $3`,
		scopeID, group, kind,
	).Scan(&uid); err != nil {
		t.Fatalf("read confirmed_xrd_uid (%s, %s/%s): %v", scopeID, group, kind, err)
	}
	return uid
}

func countTargetLedgerRows(ctx context.Context, t *testing.T, database *sql.DB, scopeID string) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM crossplane_satisfied_by_redrive_target_ledger WHERE target_scope_id = $1`, scopeID,
	).Scan(&n); err != nil {
		t.Fatalf("count target ledger rows: %v", err)
	}
	return n
}

func testCrossplaneCompositionRedriveBehaviorLive(t *testing.T) {
	database, _ := crossplaneRedriveProofDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	sqlDB := postgres.SQLDB{DB: database}
	factStore := factstore.NewFactStore(sqlDB)
	targetStore := crossplanestore.NewCrossplaneCompositionTargetStore(sqlDB)
	ledgerStore := crossplanestore.NewCrossplaneRedriveTargetLedgerStore(sqlDB)
	stateStore := crossplanestore.NewCrossplaneRedriveStateStore(sqlDB)
	queue := reducerqueue.NewReducerQueue(sqlDB, "comp-redrive-worker", 10*time.Minute)
	queue.ClaimDomain = reducer.DomainCrossplaneSatisfiedByMaterialization

	sweeper := crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       statusstore.SQLQueryer{DB: database},
		State:    stateStore,
		Replayer: queue,
		Owner:    "comp-redrive-projector",
	}

	const (
		compScope = "scope-comp-a"
		compGen1  = "gen-comp-a-1"
		xrdScopeB = "scope-xrd-b"
		xrdScopeC = "scope-xrd-c"
		group     = "db.example.org"
		compKind  = "XPostgreSQL"
		claimKind = "PostgreSQL"
	)

	// 1. Composition lands BEFORE XRD -> unresolved, confirmed_xrd_uid = "".
	seedCrossplaneCompositionScope(ctx, t, database, compScope, compGen1, "comp:pg", group, compKind, now)
	spyWriter := &compositionRedriveSpyWriter{}
	runHandler := func(scopeID, genID string, confirmAll bool) {
		t.Helper()
		h := crossplane.CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          factStore,
			EdgeWriter:          spyWriter,
			RedriveTargetLedger: ledgerStore,
			EdgeExistenceReader: &crossplaneRedriveFakeEdgeExistenceReader{confirmAll: confirmAll},
			CompositionTargets:  targetStore,
		}
		if _, err := h.Handle(ctx, reducercontract.Intent{
			IntentID:     "intent-" + scopeID + "-" + genID,
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducer.DomainCrossplaneSatisfiedByMaterialization,
		}); err != nil {
			t.Fatalf("Handle(%s, %s): %v", scopeID, genID, err)
		}
	}
	runHandler(compScope, compGen1, true)
	if len(spyWriter.written) != 0 {
		t.Fatalf("initial composition before XRD wrote %#v, want 0", spyWriter.written)
	}
	if got := readConfirmedXRDUID(ctx, t, database, compScope, group, compKind); got != "" {
		t.Fatalf("initial confirmed_xrd_uid = %q, want empty", got)
	}

	// XRD lands in Scope B -> Sweep discovers Scope A via composition leg.
	seedCrossplaneCompositeXRD(ctx, t, database, xrdScopeB, "gen-xrd-b-1", "xrd:pg-v1", group, compKind, claimKind, now.Add(time.Minute))
	res, err := sweeper.Sweep(ctx, xrdScopeB, "gen-xrd-b-1")
	if err != nil || res.Outcome != crossplanestore.CrossplaneRedriveOutcomeCompletedForTest || res.TargetsEnqueued != 1 || res.CompositionTargetsEnqueued != 1 {
		t.Fatalf("sweep v1 = (%+v, %v), want completed with 1 composition target", res, err)
	}

	// Unconfirmed write keeps confirmed_xrd_uid == "".
	runHandler(compScope, compGen1, false)
	if got := readConfirmedXRDUID(ctx, t, database, compScope, group, compKind); got != "" {
		t.Fatalf("unconfirmed confirmed_xrd_uid = %q, want empty", got)
	}
	// Confirmed write stamps confirmed_xrd_uid == "xrd:pg-v1" and NEVER touches Claim ledger.
	runHandler(compScope, compGen1, true)
	if len(spyWriter.written) != 1 || spyWriter.written[0]["rel_type"] != "IMPLEMENTS" || spyWriter.written[0]["xrd_uid"] != "xrd:pg-v1" {
		t.Fatalf("written after XRD v1 = %#v, want IMPLEMENTS -> xrd:pg-v1", spyWriter.written)
	}
	if got := readConfirmedXRDUID(ctx, t, database, compScope, group, compKind); got != "xrd:pg-v1" {
		t.Fatalf("confirmed_xrd_uid = %q, want xrd:pg-v1", got)
	}
	if got := countTargetLedgerRows(ctx, t, database, compScope); got != 0 {
		t.Fatalf("target ledger rows for composition scope = %d, want 0", got)
	}

	// 2. Unchanged XRD resync skips confirmed scope (0 enqueued).
	seedCrossplaneCompositeXRD(ctx, t, database, xrdScopeB, "gen-xrd-b-2", "xrd:pg-v1", group, compKind, claimKind, now.Add(2*time.Minute))
	res, err = sweeper.Sweep(ctx, xrdScopeB, "gen-xrd-b-2")
	if err != nil || res.TargetsEnqueued != 0 || res.CompositionTargetsEnqueued != 0 {
		t.Fatalf("unchanged resync sweep = (%+v, %v), want 0 targets", res, err)
	}

	// 3. XRD UID mutation / file move re-drives Composition scope.
	seedCrossplaneCompositeXRD(ctx, t, database, xrdScopeB, "gen-xrd-b-3", "xrd:pg-v2", group, compKind, claimKind, now.Add(3*time.Minute))
	res, err = sweeper.Sweep(ctx, xrdScopeB, "gen-xrd-b-3")
	if err != nil || res.TargetsEnqueued != 1 || res.CompositionTargetsEnqueued != 1 {
		t.Fatalf("mutated XRD sweep = (%+v, %v), want 1 composition target", res, err)
	}
	runHandler(compScope, compGen1, true)
	if len(spyWriter.written) != 1 || spyWriter.written[0]["xrd_uid"] != "xrd:pg-v2" {
		t.Fatalf("written after XRD v2 = %#v, want IMPLEMENTS -> xrd:pg-v2", spyWriter.written)
	}
	if got := readConfirmedXRDUID(ctx, t, database, compScope, group, compKind); got != "xrd:pg-v2" {
		t.Fatalf("confirmed_xrd_uid after v2 = %q, want xrd:pg-v2", got)
	}

	// 4. Ambiguity transition (2nd XRD in Scope C) re-drives, retracts stale IMPLEMENTS, resets confirmed_xrd_uid = "".
	seedCrossplaneCompositeXRD(ctx, t, database, xrdScopeC, "gen-xrd-c-1", "xrd:pg-dup", group, compKind, claimKind, now.Add(4*time.Minute))
	res, err = sweeper.Sweep(ctx, xrdScopeC, "gen-xrd-c-1")
	if err != nil || res.TargetsEnqueued != 1 || res.CompositionTargetsEnqueued != 1 {
		t.Fatalf("ambiguity sweep = (%+v, %v), want 1 composition target", res, err)
	}
	retractBefore := spyWriter.retractCalls
	runHandler(compScope, compGen1, true)
	if spyWriter.retractCalls <= retractBefore || len(spyWriter.written) != 0 {
		t.Fatalf("ambiguity run retractCalls=%d (before %d) written=%#v, want retract + 0 edges", spyWriter.retractCalls, retractBefore, spyWriter.written)
	}
	if got := readConfirmedXRDUID(ctx, t, database, compScope, group, compKind); got != "" {
		t.Fatalf("confirmed_xrd_uid after ambiguity = %q, want empty", got)
	}

	// 5. Negative: XRD with ONLY claim_kind matching composite_kind does NOT trigger Composition redrive.
	seedCrossplaneCompositionScope(ctx, t, database, "scope-comp-neg", "gen-comp-neg-1", "comp:neg", "neg.example.org", "XMatchOnlyClaim", now)
	runHandler("scope-comp-neg", "gen-comp-neg-1", true)
	seedCrossplaneCompositeXRD(ctx, t, database, "scope-xrd-neg", "gen-xrd-neg-1", "xrd:neg", "neg.example.org", "XDifferentComposite", "XMatchOnlyClaim", now.Add(time.Minute))
	res, err = sweeper.Sweep(ctx, "scope-xrd-neg", "gen-xrd-neg-1")
	if err != nil || res.TargetsEnqueued != 0 || res.CompositionTargetsEnqueued != 0 {
		t.Fatalf("claim_kind-only sweep = (%+v, %v), want 0 targets", res, err)
	}

	// 6. Quiet delta G2 in Scope Q still rediscovers (scope-q, gen-q-2) on XRD arrival.
	seedCrossplaneCompositionScope(ctx, t, database, "scope-comp-quiet", "gen-quiet-1", "comp:quiet", "quiet.example.org", "XQuiet", now)
	runHandler("scope-comp-quiet", "gen-quiet-1", true)
	// Advance Scope Q to quiet delta G2 without running handler on G2.
	crossplaneRedriveMustExec(ctx, t, database, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = 'scope-comp-quiet' AND status = 'active'`)
	crossplaneRedriveMustExec(ctx, t, database, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, is_delta, payload)
		VALUES ('gen-quiet-2','scope-comp-quiet','sync',$1,$1,'active',$1,TRUE,'{}'::jsonb)
	`, now.Add(2*time.Minute))
	crossplaneRedriveMustExec(ctx, t, database, `UPDATE ingestion_scopes SET active_generation_id = 'gen-quiet-2' WHERE scope_id = 'scope-comp-quiet'`)

	seedCrossplaneCompositeXRD(ctx, t, database, "scope-xrd-quiet", "gen-xrd-quiet-1", "xrd:quiet-1", "quiet.example.org", "XQuiet", "", now.Add(3*time.Minute))
	quietReplayer := &countingReplayer{inner: queue}
	quietSweeper := sweeper
	quietSweeper.Replayer = quietReplayer
	res, err = quietSweeper.Sweep(ctx, "scope-xrd-quiet", "gen-xrd-quiet-1")
	if err != nil || res.TargetsEnqueued != 1 || res.CompositionTargetsEnqueued != 1 {
		t.Fatalf("quiet delta sweep = (%+v, %v), want 1 composition target", res, err)
	}
	if len(quietReplayer.calls) != 1 || quietReplayer.calls[0] != "scope-comp-quiet@gen-quiet-2" {
		t.Fatalf("quiet delta replayer calls = %v, want [scope-comp-quiet@gen-quiet-2]", quietReplayer.calls)
	}

	// 7. Superseded generation fence on ReplaceScopeTargets & UpdateConfirmedXRD + preservation of confirmed_xrd_uid.
	k1 := crossplane.CompositionTargetKey{CompositeGroup: "fence.example.org", CompositeKind: "XOne"}
	k2 := crossplane.CompositionTargetKey{CompositeGroup: "fence.example.org", CompositeKind: "XTwo"}
	k3 := crossplane.CompositionTargetKey{CompositeGroup: "fence.example.org", CompositeKind: "XThree"}
	seedCrossplaneCompositionScope(ctx, t, database, "scope-fence", "gen-fence-1", "comp:fence", k1.CompositeGroup, k1.CompositeKind, now)
	hasNew, err := targetStore.ReplaceScopeTargets(ctx, "scope-fence", "gen-fence-1", []crossplane.CompositionTargetKey{k1, k2})
	if err != nil || !hasNew {
		t.Fatalf("initial ReplaceScopeTargets = (%v, %v), want (true, nil)", hasNew, err)
	}
	if err := targetStore.UpdateConfirmedXRD(ctx, "scope-fence", "gen-fence-1", k1, "xrd:fence-1"); err != nil {
		t.Fatalf("UpdateConfirmedXRD: %v", err)
	}
	hasNew, err = targetStore.ReplaceScopeTargets(ctx, "scope-fence", "gen-fence-1", []crossplane.CompositionTargetKey{k1, k3})
	if err != nil || !hasNew {
		t.Fatalf("replace with k3 = (%v, %v), want (true, nil)", hasNew, err)
	}
	if got := readConfirmedXRDUID(ctx, t, database, "scope-fence", k1.CompositeGroup, k1.CompositeKind); got != "xrd:fence-1" {
		t.Fatalf("k1 confirmed_xrd_uid after replace = %q, want xrd:fence-1 preserved", got)
	}
	if got := readConfirmedXRDUID(ctx, t, database, "scope-fence", k3.CompositeGroup, k3.CompositeKind); got != "" {
		t.Fatalf("k3 confirmed_xrd_uid = %q, want empty", got)
	}
	var k2Count int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM crossplane_composition_targets WHERE scope_id = 'scope-fence' AND composite_kind = 'XTwo'`).Scan(&k2Count); err != nil || k2Count != 0 {
		t.Fatalf("removed k2 count = (%d, %v), want 0", k2Count, err)
	}
	hasNew, err = targetStore.ReplaceScopeTargets(ctx, "scope-fence", "gen-fence-1", []crossplane.CompositionTargetKey{k1, k3})
	if err != nil || hasNew {
		t.Fatalf("idempotent ReplaceScopeTargets = (%v, %v), want (false, nil)", hasNew, err)
	}
	// Advance scope-fence to gen-fence-2; stale gen-fence-1 writes must be ignored.
	crossplaneRedriveMustExec(ctx, t, database, `UPDATE ingestion_scopes SET active_generation_id = 'gen-fence-2' WHERE scope_id = 'scope-fence'`)
	hasNew, err = targetStore.ReplaceScopeTargets(ctx, "scope-fence", "gen-fence-1", nil)
	if err != nil || hasNew {
		t.Fatalf("superseded ReplaceScopeTargets = (%v, %v), want (false, nil)", hasNew, err)
	}
	if got := readConfirmedXRDUID(ctx, t, database, "scope-fence", k1.CompositeGroup, k1.CompositeKind); got != "xrd:fence-1" {
		t.Fatalf("superseded replace mutated k1: %q", got)
	}
	if _, err := targetStore.ReplaceScopeTargets(ctx, "scope-fence", "gen-fence-2", []crossplane.CompositionTargetKey{k1, k3}); err != nil {
		t.Fatalf("gen-fence-2 ReplaceScopeTargets: %v", err)
	}
	if err := targetStore.UpdateConfirmedXRD(ctx, "scope-fence", "gen-fence-1", k1, ""); err != nil {
		t.Fatalf("stale UpdateConfirmedXRD: %v", err)
	}
	if got := readConfirmedXRDUID(ctx, t, database, "scope-fence", k1.CompositeGroup, k1.CompositeKind); got != "xrd:fence-1" {
		t.Fatalf("stale UpdateConfirmedXRD clobbered gen-fence-2 confirmed_xrd_uid: %q", got)
	}

	// 8. Shared seenTargets dedupe (Claim + Composition in same scope).
	seedCrossplaneRedriveClaimScope(ctx, t, database, "scope-mixed", "gen-mixed-1", "mixed.example.org", "MixedClaim", 1, now)
	seedCrossplaneCompositionScope(ctx, t, database, "scope-mixed", "gen-mixed-1", "comp:mixed", "mixed.example.org", "XMixed", now)
	runHandler("scope-mixed", "gen-mixed-1", true)
	seedCrossplaneCompositeXRD(ctx, t, database, "scope-xrd-mixed", "gen-xrd-mixed-1", "xrd:mixed-1", "mixed.example.org", "XMixed", "MixedClaim", now.Add(time.Minute))
	mixedReplayer := &countingReplayer{inner: queue}
	mixedSweeper := sweeper
	mixedSweeper.Replayer = mixedReplayer
	res, err = mixedSweeper.Sweep(ctx, "scope-xrd-mixed", "gen-xrd-mixed-1")
	if err != nil || res.TargetsEnqueued != 1 || res.CompositionTargetsEnqueued != 0 {
		t.Fatalf("shared seenTargets sweep = (%+v, %v), want 1 total target (deduped in composition leg)", res, err)
	}
	if len(mixedReplayer.calls) != 1 || mixedReplayer.calls[0] != "scope-mixed@gen-mixed-1" {
		t.Fatalf("shared seenTargets replayer calls = %v, want single schedule", mixedReplayer.calls)
	}

	// 9. SweepBatch crash-recovery on composition leg.
	seedCrossplaneCompositionScope(ctx, t, database, "scope-comp-recover", "gen-comp-recover-1", "comp:recover", "recover.example.org", "XRecover", now)
	runHandler("scope-comp-recover", "gen-comp-recover-1", true)
	seedCrossplaneCompositeXRD(ctx, t, database, "scope-xrd-recover", "gen-xrd-recover-1", "xrd:recover-1", "recover.example.org", "XRecover", "", now.Add(time.Minute))

	failingSweeper := sweeper
	failingSweeper.Replayer = &countingReplayer{inner: queue, fail: true}
	failingSweeper.LeaseDuration = time.Second
	if _, err := failingSweeper.Sweep(ctx, "scope-xrd-recover", "gen-xrd-recover-1"); err == nil {
		t.Fatal("failing sweeper Sweep() = nil, want injected error")
	}
	// Expire claim lease so SweepBatch reclaims and completes the composition leg.
	crossplaneRedriveMustExec(ctx, t, database, `
		UPDATE crossplane_satisfied_by_redrive_state
		SET claim_expires_at = NOW() - INTERVAL '1 minute'
		WHERE xrd_scope_id = 'scope-xrd-recover' AND xrd_generation_id = 'gen-xrd-recover-1'
	`)
	recoverReplayer := &countingReplayer{inner: queue}
	batchSweeper := sweeper
	batchSweeper.Replayer = recoverReplayer
	batchResults, batchErr := batchSweeper.SweepBatch(ctx, 10)
	if batchErr != nil || len(batchResults) != 1 || batchResults[0].CompositionTargetsEnqueued != 1 || batchResults[0].Outcome != crossplanestore.CrossplaneRedriveOutcomeCompletedForTest {
		t.Fatalf("SweepBatch recovery = (%+v, %v), want 1 completed result with 1 composition target", batchResults, batchErr)
	}
	if len(recoverReplayer.calls) != 1 || recoverReplayer.calls[0] != "scope-comp-recover@gen-comp-recover-1" {
		t.Fatalf("SweepBatch replayer calls = %v, want [scope-comp-recover@gen-comp-recover-1]", recoverReplayer.calls)
	}
}
