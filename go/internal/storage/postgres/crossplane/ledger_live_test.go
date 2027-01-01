// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// TestCrossplaneRedriveDeadLetteredTargetIsNotPermanentlySuppressedLive is the
// hostile-read regression for the ledger-write-timing bug: the cross-scope
// redrive sweep requests durable scheduling of a target's SATISFIED_BY intent
// via ReplayCrossplaneSatisfiedByMaterialization. A successful request returns
// without waiting for or proving successful handler or edge completion. The
// original (rejected) design had the SWEEP write the ledger immediately after
// that request. If the intent later dead-lettered (a handler bug, or an
// infra outage exceeding the retry budget -- auto-retry-on-dead-letter is
// disabled by default,
// cmd/reducer/poison_liveness_wiring.go), that design would PERMANENTLY and
// SILENTLY mark the (target scope, XRD identity) pair satisfied, since the
// ledger's primary key is not generation-scoped and never expires --
// reopening the exact false-negative window #5476 exists to close, worse
// than the original bug because it is now silent and permanent. This proves
// the fix: because the sweep no longer writes the ledger (only the reducer
// handler does, and only after it actually commits an edge), a
// dead-lettered target is never marked satisfied. The next sweep reports
// unschedulable work and remains reclaimable for operator repair.
func TestCrossplaneRedriveDeadLetteredTargetIsNotPermanentlySuppressedLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const (
		xrdScopeID    = "scope-xrd-deadletter"
		group         = "example.org"
		claimKind     = "XExampleClaim"
		targetScopeID = "scope-claim-deadletter"
		targetGenID   = "gen-claim-deadletter-001"
	)

	seedCrossplaneRedriveClaimScope(ctx, t, db, targetScopeID, targetGenID, group, claimKind, 1, now)

	reducerQueue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "test-owner", time.Minute)
	sweeper := crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       statusstore.SQLQueryer{DB: db},
		State:    crossplanestore.NewCrossplaneRedriveStateStore(postgres.SQLDB{DB: db}),
		Replayer: reducerQueue,
		Owner:    "projector",
	}

	// (1) First XRD generation activates. The sweep enqueues the target's
	// intent but does NOT write the ledger; the handler records it only after
	// committing an edge.
	const xrdGen1 = "gen-xrd-deadletter-001"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen1, group, claimKind, now)
	first, err := sweeper.Sweep(ctx, xrdScopeID, xrdGen1)
	if err != nil {
		t.Fatalf("first sweep: %v", err)
	}
	if first.TargetsEnqueued != 1 {
		t.Fatalf("expected the first sweep to enqueue 1 target, got %d", first.TargetsEnqueued)
	}
	assertCrossplaneRedriveLedgerEntry(ctx, t, db, targetScopeID, group, claimKind, false)

	// (2) The intent's underlying work item dead-letters WITHOUT the handler
	// ever successfully committing an edge -- simulating a handler bug or an
	// infra outage that exhausts the retry budget (auto-retry-on-dead-letter
	// is disabled by default in production).
	forceCrossplaneRedriveWorkItemDeadLetter(ctx, t, db, targetScopeID, targetGenID)

	// (3) The XRD platform repo produces a SECOND generation carrying the
	// SAME (group, claim_kind) identity (e.g. an unrelated file edit). If the
	// ledger had been written at enqueue time, this second sweep would
	// wrongly skip the target forever. The target remains unsatisfied, but
	// its dead-lettered work item cannot be silently reopened by a sweep.
	const xrdGen2 = "gen-xrd-deadletter-002"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen2, group, claimKind, now.Add(time.Hour))
	sweeper.LeaseDuration = 300 * time.Millisecond
	second, err := sweeper.Sweep(ctx, xrdScopeID, xrdGen2)
	if err == nil {
		t.Fatalf("second sweep = %+v, want unschedulable dead-letter error", second)
	}
	if second.TargetsEnqueued != 0 {
		t.Fatalf("second sweep enqueued %d targets, want zero", second.TargetsEnqueued)
	}
	assertCrossplaneRedriveLedgerEntry(ctx, t, db, targetScopeID, group, claimKind, false)
	assertCrossplaneRedriveStateStatus(ctx, t, db, xrdScopeID, xrdGen2, "claimed")
	var status string
	if err := db.QueryRowContext(ctx, `
		SELECT status FROM fact_work_items
		WHERE scope_id = $1 AND generation_id = $2
		  AND stage = 'reducer' AND domain = 'crossplane_satisfied_by_materialization'
	`, targetScopeID, targetGenID).Scan(&status); err != nil {
		t.Fatalf("read dead-lettered target: %v", err)
	}
	if status != "dead_letter" {
		t.Fatalf("target status after failed sweep = %q, want dead_letter", status)
	}
	time.Sleep(500 * time.Millisecond)
	results, err := sweeper.SweepBatch(ctx, 1)
	if err == nil || len(results) != 0 {
		t.Fatalf("catch-up of dead-lettered target = (%+v, %v), want no completed sweep and an error", results, err)
	}
	assertCrossplaneRedriveStateStatus(ctx, t, db, xrdScopeID, xrdGen2, "claimed")
}

// TestCrossplaneRedriveSuccessfulMaterializationWritesLedgerThenSkipsLive
// proves the correct half of the fix: when the reducer handler actually
// commits a SATISFIED_BY edge, IT (not the sweep) records the ledger entry,
// and a later sweep for the SAME (group, claim_kind) identity then correctly
// skips the already-satisfied target -- closing the original #5476 P1-b
// regression (a repeat XRD-repo sync must not re-enqueue an already-resolved
// target forever) the correct way.
func TestCrossplaneRedriveSuccessfulMaterializationWritesLedgerThenSkipsLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const (
		xrdScopeID    = "scope-xrd-satisfy-skip"
		group         = "example.org"
		claimKind     = "XExampleClaim"
		targetScopeID = "scope-claim-satisfy-skip"
		targetGenID   = "gen-claim-satisfy-skip-001"
	)

	seedCrossplaneRedriveClaimScope(ctx, t, db, targetScopeID, targetGenID, group, claimKind, 1, now)

	const xrdGen1 = "gen-xrd-satisfy-skip-001"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen1, group, claimKind, now)

	// The target's own SATISFIED_BY materialization runs directly (as the
	// reducer would after the intent is claimed) and successfully commits an
	// edge -- the handler itself records the ledger entry after the edge
	// write succeeds.
	factStore := factstore.NewFactStore(postgres.SQLDB{DB: db})
	ledger := crossplanestore.NewCrossplaneRedriveTargetLedgerStore(postgres.SQLDB{DB: db})
	handler := crossplane.CrossplaneSatisfiedByMaterializationHandler{
		FactLoader:          factStore,
		EdgeWriter:          &crossplaneRedriveSpyEdgeWriter{},
		RedriveTargetLedger: ledger,
		EdgeExistenceReader: &crossplaneRedriveFakeEdgeExistenceReader{confirmAll: true},
	}
	intent := reducercontract.Intent{
		IntentID:     "intent-satisfy-skip-1",
		ScopeID:      targetScopeID,
		GenerationID: targetGenID,
		Domain:       reducer.DomainCrossplaneSatisfiedByMaterialization,
		AttemptCount: 1,
	}
	if _, err := handler.Handle(ctx, intent); err != nil {
		t.Fatalf("handle intent: %v", err)
	}
	spy := handler.EdgeWriter.(*crossplaneRedriveSpyEdgeWriter)
	if len(spy.written) != 1 {
		t.Fatalf("expected the handler to resolve exactly 1 edge, got %d: %v", len(spy.written), spy.written)
	}
	assertCrossplaneRedriveLedgerEntry(ctx, t, db, targetScopeID, group, claimKind, true)

	// A later XRD generation with the SAME identity must now skip the
	// already-satisfied target.
	reducerQueue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "test-owner", time.Minute)
	sweeper := crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       statusstore.SQLQueryer{DB: db},
		State:    crossplanestore.NewCrossplaneRedriveStateStore(postgres.SQLDB{DB: db}),
		Replayer: reducerQueue,
		Owner:    "projector",
	}
	const xrdGen2 = "gen-xrd-satisfy-skip-002"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen2, group, claimKind, now.Add(time.Hour))
	result, err := sweeper.Sweep(ctx, xrdScopeID, xrdGen2)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.TargetsEnqueued != 0 {
		t.Fatalf("expected the already-satisfied target to be skipped, got TargetsEnqueued=%d", result.TargetsEnqueued)
	}
}

// TestCrossplaneRedriveUnconfirmedEdgeNotLedgeredAndReenqueuedLive is the
// issue #5476 P1-b regression: cypher.CrossplaneSatisfiedByEdgeWriter's
// MATCH-MATCH-MERGE deliberately no-ops -- returning nil, not an error --
// when a row's Claim or XRD endpoint node is absent from the graph. Before
// this fix, WriteCrossplaneSatisfiedByEdges returning nil was treated as
// proof every resolved row's edge committed, so recordRedriveLedger recorded
// the target as PERMANENTLY satisfied even though no edge was ever created --
// the exact silent false-negative the ledger exists to prevent, now
// triggered by a missing endpoint instead of enqueue-time-vs-commit-time
// ordering (the sibling regression above). This proves the fix: when the
// post-write existence check confirms NOTHING (simulating every resolved
// row's endpoint being absent from the graph), no ledger entry is recorded,
// and a LATER sweep for the same (group, claim_kind) identity still
// re-enqueues the target instead of wrongly skipping it as already-satisfied.
func TestCrossplaneRedriveUnconfirmedEdgeNotLedgeredAndReenqueuedLive(t *testing.T) {
	db, _ := crossplaneRedriveProofDB(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const (
		xrdScopeID    = "scope-xrd-unconfirmed"
		group         = "example.org"
		claimKind     = "XExampleClaim"
		targetScopeID = "scope-claim-unconfirmed"
		targetGenID   = "gen-claim-unconfirmed-001"
	)

	seedCrossplaneRedriveClaimScope(ctx, t, db, targetScopeID, targetGenID, group, claimKind, 1, now)

	const xrdGen1 = "gen-xrd-unconfirmed-001"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen1, group, claimKind, now)

	// The write "succeeds" (the spy returns nil, mirroring the real writer's
	// no-op-but-nil-error behavior when an endpoint is absent), but the
	// existence check confirms NOTHING -- simulating the MERGE having
	// silently no-oped because the XRD node was not actually present in the
	// graph at write time.
	factStore := factstore.NewFactStore(postgres.SQLDB{DB: db})
	ledger := crossplanestore.NewCrossplaneRedriveTargetLedgerStore(postgres.SQLDB{DB: db})
	handler := crossplane.CrossplaneSatisfiedByMaterializationHandler{
		FactLoader:          factStore,
		EdgeWriter:          &crossplaneRedriveSpyEdgeWriter{},
		RedriveTargetLedger: ledger,
		EdgeExistenceReader: &crossplaneRedriveFakeEdgeExistenceReader{confirmAll: false},
	}
	intent := reducercontract.Intent{
		IntentID:     "intent-unconfirmed-1",
		ScopeID:      targetScopeID,
		GenerationID: targetGenID,
		Domain:       reducer.DomainCrossplaneSatisfiedByMaterialization,
		AttemptCount: 1,
	}
	if _, err := handler.Handle(ctx, intent); err != nil {
		t.Fatalf("handle intent: %v", err)
	}
	spy := handler.EdgeWriter.(*crossplaneRedriveSpyEdgeWriter)
	if len(spy.written) != 1 {
		t.Fatalf("expected the handler to resolve exactly 1 edge row (write attempted), got %d: %v", len(spy.written), spy.written)
	}
	// No ledger entry: the write "succeeded" but the edge was never
	// confirmed present.
	assertCrossplaneRedriveLedgerEntry(ctx, t, db, targetScopeID, group, claimKind, false)

	// A later XRD generation with the SAME identity must RE-enqueue the
	// target, not skip it as already-satisfied.
	reducerQueue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "test-owner", time.Minute)
	sweeper := crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       statusstore.SQLQueryer{DB: db},
		State:    crossplanestore.NewCrossplaneRedriveStateStore(postgres.SQLDB{DB: db}),
		Replayer: reducerQueue,
		Owner:    "projector",
	}
	const xrdGen2 = "gen-xrd-unconfirmed-002"
	seedCrossplaneRedriveXRD(ctx, t, db, xrdScopeID, xrdGen2, group, claimKind, now.Add(time.Hour))
	result, err := sweeper.Sweep(ctx, xrdScopeID, xrdGen2)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.TargetsEnqueued != 1 {
		t.Fatalf("expected the unconfirmed target to be RE-enqueued (not permanently suppressed), got TargetsEnqueued=%d", result.TargetsEnqueued)
	}
}

// forceCrossplaneRedriveWorkItemDeadLetter directly transitions the target
// scope's SATISFIED_BY reducer work item to 'dead_letter', simulating an
// exhausted retry budget without needing to drive the real claim/fail loop
// through every retry.
func forceCrossplaneRedriveWorkItemDeadLetter(ctx context.Context, t *testing.T, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	result, err := db.ExecContext(ctx, `
		UPDATE fact_work_items
		SET status = 'dead_letter',
		    lease_owner = NULL,
		    claim_until = NULL,
		    visible_at = NULL,
		    failure_class = 'test_injected_dead_letter'
		WHERE scope_id = $1 AND generation_id = $2
		  AND stage = 'reducer' AND domain = 'crossplane_satisfied_by_materialization'
	`, scopeID, generationID)
	if err != nil {
		t.Fatalf("force dead_letter: %v", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		t.Fatalf("force dead_letter rows affected: %v", err)
	}
	if rowsAffected == 0 {
		t.Fatalf("expected an existing work item for scope %q generation %q to force into dead_letter", scopeID, generationID)
	}
}
