// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// producerSettlePhaseGateDB wraps SQLDB to observe whether fact_records or
// scope_replay_floor scans run outside or inside BeginProducerSettle's write
// transaction, and can pause deterministically before a matching query or
// before Begin so concurrent PG18 sessions can prove zero locks are held.
type producerSettlePhaseGateDB struct {
	SQLDB
	pauseOnQuery func(query string, args []any) bool
	pauseOnBegin bool

	mu            sync.Mutex
	beginCalls    int
	outerFactScan int
	txFactScan    int
	pausedOnce    bool
	parked        chan struct{}
	release       chan struct{}
}

func newProducerSettlePhaseGateDB(database *sql.DB, pauseOnQuery func(string, []any) bool, pauseOnBegin bool) *producerSettlePhaseGateDB {
	return &producerSettlePhaseGateDB{
		SQLDB:        SQLDB{DB: database},
		pauseOnQuery: pauseOnQuery,
		pauseOnBegin: pauseOnBegin,
		parked:       make(chan struct{}),
		release:      make(chan struct{}),
	}
}

func (g *producerSettlePhaseGateDB) maybePause(ctx context.Context) error {
	g.mu.Lock()
	if g.pausedOnce {
		g.mu.Unlock()
		return nil
	}
	g.pausedOnce = true
	g.mu.Unlock()
	close(g.parked)
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isProducerPhase1ScanQuery(query string) bool {
	return strings.Contains(query, "fact_records") || strings.Contains(query, "scope_replay_floor")
}

func (g *producerSettlePhaseGateDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if isProducerPhase1ScanQuery(query) {
		g.mu.Lock()
		g.outerFactScan++
		g.mu.Unlock()
	}
	if g.pauseOnQuery != nil && g.pauseOnQuery(query, args) {
		if err := g.maybePause(ctx); err != nil {
			return nil, err
		}
	}
	return g.SQLDB.QueryContext(ctx, query, args...)
}

func (g *producerSettlePhaseGateDB) Begin(ctx context.Context) (db.Transaction, error) {
	if g.pauseOnBegin {
		if err := g.maybePause(ctx); err != nil {
			return nil, err
		}
	}
	g.mu.Lock()
	g.beginCalls++
	g.mu.Unlock()
	tx, err := g.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &producerSettlePhaseGateTx{Transaction: tx, gate: g}, nil
}

func (g *producerSettlePhaseGateDB) counts() (begins, outerScans, txScans int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.beginCalls, g.outerFactScan, g.txFactScan
}

type producerSettlePhaseGateTx struct {
	db.Transaction
	gate *producerSettlePhaseGateDB
}

func (t *producerSettlePhaseGateTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if isProducerPhase1ScanQuery(query) {
		t.gate.mu.Lock()
		t.gate.txFactScan++
		t.gate.mu.Unlock()
	}
	if t.gate.pauseOnQuery != nil && t.gate.pauseOnQuery(query, args) {
		if err := t.gate.maybePause(ctx); err != nil {
			return nil, err
		}
	}
	return t.Transaction.QueryContext(ctx, query, args...)
}

// runProducerSettlePhase1HoistLiveSubtest proves #13138 on live PG18:
//  1. While Phase 1 fact_records/scope_replay_floor scans are in flight, zero
//     row locks are held on ingestion_scopes, producer_activation_obligations,
//     or fact_work_items: concurrent UPDATE ingestion_scopes and UPDATE
//     fact_work_items SET claim_until succeed immediately, and pg_locks shows
//     zero write/row locks for the settle backend.
//  2. An obsolete generation whose facts were cleared still retires obsolete
//     (never inapplicable), and a scope advancing during Phase 1 retires
//     obsolete without reopening any consumer work items.
//  3. A lease expiring during Phase 1 returns not_owner without reopening any
//     consumer work items.
func runProducerSettlePhase1HoistLiveSubtest(t *testing.T, dsn string, at time.Time) {
	t.Helper()

	t.Run("zero_row_locks_during_phase1_reads", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const (
			digest  = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
			arn     = "arn:aws:ec2:us-east-1:123456789012:instance/i-hoist-phase1"
			k8sItem = "gen-hoist-k8s/kubernetes_correlation_materialization"
			drfItem = "gen-hoist-aws/aws_cloud_runtime_drift"
		)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "git:prod-hoist", "repository", "git", "git", "gen-prod-hoist", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-hoist-oci", "git:prod-hoist", "gen-prod-hoist", "oci_registry.image_manifest", "oci_registry",
			fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)
		seedProducerLockOrderFact(t, ctx, database, "prod-hoist-tsr", "git:prod-hoist", "gen-prod-hoist", "terraform_state_resource", "terraform",
			fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, arn), at)

		podPayload := fmt.Sprintf(`{"object_id":"pod-hoist","image_refs":["example/app@%s"],"containers":[{"name":"app","image":"example/app@%s","resolved_image_digest":"example/app@%s"}]}`,
			digest, digest, digest)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "k8s:hoist", "cluster", "kubernetes", "kubernetes_live", "gen-hoist-k8s", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "pod-hoist-fact", "k8s:hoist", "gen-hoist-k8s", "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, k8sItem, "k8s:hoist", "gen-hoist-k8s", "kubernetes_correlation_materialization", at.Add(-time.Hour), at.Add(-2*time.Minute))

		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:hoist", "cloud_account", "aws", "aws", "gen-hoist-aws", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-hoist-fact", "aws:hoist", "gen-hoist-aws", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, arn), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, drfItem, "aws:hoist", "gen-hoist-aws", "aws_cloud_runtime_drift", at.Add(-time.Hour), at.Add(-2*time.Minute))

		work := seedAndClaimProducerObligation(t, ctx, database, "git:prod-hoist", "gen-prod-hoist", "obl-hoist", "owner-hoist", at)

		contenderDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		var contenderPID int
		if err := contenderDB.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&contenderPID); err != nil {
			t.Fatalf("read contender pid: %v", err)
		}

		// Pause right before the aws_cloud_runtime_drift dependent scan so pre-fix
		// code would already hold ingestion_scopes + obligation + k8sItem row locks.
		gate := newProducerSettlePhaseGateDB(contenderDB, func(query string, args []any) bool {
			if !strings.Contains(query, "AND work.domain = $1") || len(args) == 0 {
				return false
			}
			dom, _ := args[0].(string)
			return dom == "aws_cloud_runtime_drift"
		}, false)

		type settleOutcome struct {
			counts  map[string]int
			outcome activation.ProducerOutcome
			err     error
		}
		done := make(chan settleOutcome, 1)
		go func() {
			store := NewIngestionStore(gate)
			store.Now = func() time.Time { return at }
			counts, outcome, err := store.SettleClaimedProducerActivation(ctx, work)
			done <- settleOutcome{counts: counts, outcome: outcome, err: err}
		}()

		select {
		case <-gate.parked:
		case res := <-done:
			t.Fatalf("settle finished early without hitting Phase 1 pause: counts=%v outcome=%q err=%v", res.counts, res.outcome, res.err)
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for Phase 1 pause")
		}

		begins, outerScans, txScans := gate.counts()
		if begins != 0 || txScans != 0 || outerScans == 0 {
			close(gate.release)
			<-done
			t.Fatalf("while paused in Phase 1: begins=%d outerScans=%d txScans=%d, want begins=0 txScans=0 outerScans>0",
				begins, outerScans, txScans)
		}

		var heldLocks int
		if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_locks l
JOIN pg_class c ON c.oid = l.relation
WHERE l.pid = $1
  AND c.relname IN ('ingestion_scopes', 'producer_activation_obligations', 'fact_work_items')
  AND l.mode NOT IN ('AccessShareLock')`, contenderPID).Scan(&heldLocks); err != nil {
			close(gate.release)
			<-done
			t.Fatalf("query pg_locks: %v", err)
		}
		if heldLocks != 0 {
			close(gate.release)
			<-done
			t.Fatalf("pg_locks reports %d write/row locks held by settle pid %d during Phase 1, want 0", heldLocks, contenderPID)
		}

		// Concurrent UPDATE ingestion_scopes and UPDATE fact_work_items SET claim_until
		// must succeed immediately under a 250ms lock_timeout while Phase 1 is paused.
		writerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		writerTx, err := writerDB.BeginTx(ctx, nil)
		if err != nil {
			close(gate.release)
			<-done
			t.Fatalf("begin concurrent writer tx: %v", err)
		}
		if _, err := writerTx.ExecContext(ctx, `SET LOCAL lock_timeout = '250ms'`); err != nil {
			_ = writerTx.Rollback()
			close(gate.release)
			<-done
			t.Fatalf("set writer lock_timeout: %v", err)
		}
		if _, err := writerTx.ExecContext(ctx,
			`UPDATE ingestion_scopes SET observed_at = observed_at WHERE scope_id = 'git:prod-hoist'`); err != nil {
			_ = writerTx.Rollback()
			close(gate.release)
			<-done
			t.Fatalf("concurrent UPDATE ingestion_scopes blocked during Phase 1: %v", err)
		}
		if _, err := writerTx.ExecContext(ctx,
			`UPDATE fact_work_items SET claim_until = $1 WHERE work_item_id = $2`, at.Add(time.Minute), k8sItem); err != nil {
			_ = writerTx.Rollback()
			close(gate.release)
			<-done
			t.Fatalf("concurrent UPDATE fact_work_items SET claim_until blocked during Phase 1: %v", err)
		}
		if err := writerTx.Commit(); err != nil {
			close(gate.release)
			<-done
			t.Fatalf("commit concurrent writer tx: %v", err)
		}

		close(gate.release)
		res := <-done
		if res.err != nil {
			t.Fatalf("settle error = %v", res.err)
		}
		if res.outcome != activation.ProducerCompleted {
			t.Fatalf("settle outcome = %q, want completed", res.outcome)
		}
		if res.counts["kubernetes_correlation_materialization"] != 1 || res.counts["aws_cloud_runtime_drift"] != 1 {
			t.Fatalf("settle counts = %v, want k8s=1 and drift=1", res.counts)
		}
		_, _, txScansAfter := gate.counts()
		if txScansAfter != 0 {
			t.Fatalf("Phase 2 write tx executed %d fact_records/scope_replay_floor scans, want 0", txScansAfter)
		}
	})

	t.Run("obsolete_with_facts_cleared_retires_obsolete", func(t *testing.T) {
		ctx := context.Background()
		database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const digest = "sha256:6666666666666666666666666666666666666666666666666666666666666666"
		seedProducerLockOrderScopeAndGen(t, ctx, database, "oci:prod-obs", "container_registry_repository", "oci_registry", "oci_registry", "gen-obs-old", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-obs-fact", "oci:prod-obs", "gen-obs-old", "oci_registry.image_manifest", "oci_registry",
			fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)
		work := seedAndClaimProducerObligation(t, ctx, database, "oci:prod-obs", "gen-obs-old", "obl-obs", "owner-obs", at)

		// Advance scope to gen-obs-new and delete gen-obs-old's facts (simulating retention)
		// so Phase 1 sees carries == false. Phase 2 must still retire ProducerObsolete.
		if _, err := database.ExecContext(ctx,
			`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = 'oci:prod-obs' AND generation_id = 'gen-obs-old'`); err != nil {
			t.Fatalf("supersede gen-obs-old: %v", err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ('gen-obs-new', 'oci:prod-obs', 'snapshot', $1, $1, 'active', $1)`, at.Add(time.Minute)); err != nil {
			t.Fatalf("seed gen-obs-new: %v", err)
		}
		if _, err := database.ExecContext(ctx,
			`UPDATE ingestion_scopes SET active_generation_id = 'gen-obs-new' WHERE scope_id = 'oci:prod-obs'`); err != nil {
			t.Fatalf("advance active_generation_id: %v", err)
		}
		if _, err := database.ExecContext(ctx,
			`DELETE FROM fact_records WHERE scope_id = 'oci:prod-obs' AND generation_id = 'gen-obs-old'`); err != nil {
			t.Fatalf("clear gen-obs-old facts: %v", err)
		}

		store := NewIngestionStore(SQLDB{DB: database})
		store.Now = func() time.Time { return at.Add(2 * time.Minute) }
		counts, outcome, err := store.SettleClaimedProducerActivation(ctx, work)
		if err != nil {
			t.Fatalf("settle obsolete generation: %v", err)
		}
		if outcome != activation.ProducerObsolete {
			t.Fatalf("outcome = %q, want obsolete (must check IsActiveGeneration before !carries)", outcome)
		}
		if len(counts) != 0 {
			t.Fatalf("counts = %v, want empty", counts)
		}
		var state string
		if err := database.QueryRowContext(ctx,
			`SELECT state FROM producer_activation_obligations WHERE scope_id = 'oci:prod-obs' AND generation_id = 'gen-obs-old'`).Scan(&state); err != nil {
			t.Fatalf("read obligation state: %v", err)
		}
		if state != "obsolete" {
			t.Fatalf("obligation state = %q, want obsolete", state)
		}
	})

	t.Run("lease_expiry_during_phase1_returns_not_owner", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const (
			digest  = "sha256:7777777777777777777777777777777777777777777777777777777777777777"
			k8sItem = "gen-lease-k8s/kubernetes_correlation_materialization"
		)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "oci:prod-lease", "container_registry_repository", "oci_registry", "oci_registry", "gen-prod-lease", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-lease-fact", "oci:prod-lease", "gen-prod-lease", "oci_registry.image_manifest", "oci_registry",
			fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)

		podPayload := fmt.Sprintf(`{"object_id":"pod-lease","image_refs":["example/app@%s"],"containers":[{"name":"app","image":"example/app@%s","resolved_image_digest":"example/app@%s"}]}`,
			digest, digest, digest)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "k8s:lease", "cluster", "kubernetes", "kubernetes_live", "gen-lease-k8s", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "pod-lease-fact", "k8s:lease", "gen-lease-k8s", "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, k8sItem, "k8s:lease", "gen-lease-k8s", "kubernetes_correlation_materialization", at.Add(-time.Hour), at.Add(-2*time.Minute))

		work := seedAndClaimProducerObligation(t, ctx, database, "oci:prod-lease", "gen-prod-lease", "obl-lease", "owner-lease", at)

		contenderDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		// Pause right before BeginProducerSettle (after Phase 1 reads complete).
		gate := newProducerSettlePhaseGateDB(contenderDB, nil, true)

		type settleOutcome struct {
			counts  map[string]int
			outcome activation.ProducerOutcome
			err     error
		}
		done := make(chan settleOutcome, 1)
		go func() {
			store := NewIngestionStore(gate)
			store.Now = func() time.Time { return at }
			counts, outcome, err := store.SettleClaimedProducerActivation(ctx, work)
			done <- settleOutcome{counts: counts, outcome: outcome, err: err}
		}()

		select {
		case <-gate.parked:
		case res := <-done:
			t.Fatalf("settle finished early without hitting Begin pause: counts=%v outcome=%q err=%v", res.counts, res.outcome, res.err)
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for Begin pause")
		}

		// Verify Phase 1 reads already finished outside tx before Begin ran.
		begins, outerScans, txScans := gate.counts()
		if begins != 0 || outerScans == 0 || txScans != 0 {
			close(gate.release)
			<-done
			t.Fatalf("at Begin pause: begins=%d outerScans=%d txScans=%d, want begins=0 outerScans>0 txScans=0",
				begins, outerScans, txScans)
		}

		// Expire the lease while Phase 1 was running.
		if _, err := database.ExecContext(ctx, `
UPDATE producer_activation_obligations
SET lease_until = clock_timestamp() - interval '1 second'
WHERE scope_id = 'oci:prod-lease' AND generation_id = 'gen-prod-lease'`); err != nil {
			close(gate.release)
			<-done
			t.Fatalf("expire obligation lease: %v", err)
		}

		close(gate.release)
		res := <-done
		if res.err != nil {
			t.Fatalf("settle after lease expiry error = %v, want nil", res.err)
		}
		if res.outcome != activation.ProducerNotOwner {
			t.Fatalf("settle outcome = %q, want not_owner", res.outcome)
		}
		if len(res.counts) != 0 {
			t.Fatalf("settle counts = %v, want empty", res.counts)
		}
		var status string
		if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, k8sItem).Scan(&status); err != nil {
			t.Fatalf("read consumer status: %v", err)
		}
		if status != "succeeded" {
			t.Fatalf("consumer work item status = %q, want succeeded (no reopen on expired lease)", status)
		}
	})
}

func TestSettleClaimedProducerActivationPhase1HoistEdgeCasesHermetic(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	work := activation.ProducerObligation{
		ScopeID: "oci:hoist", GenerationID: "gen-old", LeaseOwner: "owner-1",
		LeaseToken: 3, LeaseUntil: now.Add(time.Minute), CreatedAt: now,
	}

	t.Run("obsolete generation with pruned facts still retires obsolete", func(t *testing.T) {
		t.Parallel()
		carries := false
		tx := &producerSettleFakeTx{
			activeGeneration: "gen-new", obligation: work, carriesEvidence: &carries,
		}
		fakeDB := &producerSettleFakeDB{tx: tx}
		counts, outcome, err := NewIngestionStore(fakeDB).SettleClaimedProducerActivation(t.Context(), work)
		if err != nil || outcome != activation.ProducerObsolete || len(counts) != 0 {
			t.Fatalf("got (%v, %q, %v), want ({}, obsolete, nil)", counts, outcome, err)
		}
		if len(fakeDB.queries) != 1 {
			t.Fatalf("Phase 1 queries = %d, want 1 (evidence probe only)", len(fakeDB.queries))
		}
		assertNoFactScansInProducerSettleTx(t, tx.queryCalls)
	})

	t.Run("lease expiry during phase1 returns not_owner without reopening", func(t *testing.T) {
		t.Parallel()
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID, obligation: work, leaseExpired: true,
			dependentsByDom: map[string][]string{string(reducer.DomainAWSCloudRuntimeDrift): {"work-drift-1"}},
			reopenRows:      map[string]int64{"work-drift-1": 1},
		}
		fakeDB := &producerSettleFakeDB{tx: tx}
		counts, outcome, err := NewIngestionStore(fakeDB).SettleClaimedProducerActivation(t.Context(), work)
		if err != nil || outcome != activation.ProducerNotOwner || len(counts) != 0 {
			t.Fatalf("got (%v, %q, %v), want ({}, not_owner, nil)", counts, outcome, err)
		}
		if ids := reopenedWorkItemIDsFromCalls(tx.execCalls); len(ids) != 0 {
			t.Fatalf("reopened work items = %v, want none on lease expiry", ids)
		}
		assertNoFactScansInProducerSettleTx(t, tx.queryCalls)
	})
}
