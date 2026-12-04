// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11185 disposable PostgreSQL 18 trace proof of the projector claim fence: after a reconcile re-open (store, by-identity and stamp variants), a refinalize re-run, or a sibling refinalize_ row claimed at the same attempt, a stale holder's Heartbeat, write marker, retry Fail, dead-letter Fail and Ack are each refused with ErrProjectorClaimRejected and the current holder's row is untouched; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// This file is the #11185 trace proof. Every projector worker in a process
// shares one lease owner, so a claim is fenced only by the work row and the
// attempt it took. On main a reproject or refinalize re-open lowered
// attempt_count, and the fence did not name the work row, so a stale holder of
// an earlier claim matched a later claim (on the same row after a re-open, or
// on a sibling row of the same scope generation) and its Heartbeat, write
// marker, Fail and Ack were accepted. Each cell runs one stale operation on a
// fresh scope, so an accepted stale write cannot leak into another cell.

// staleFenceRetryableError is a retryable projection failure, so Fail takes
// the retry path.
type staleFenceRetryableError struct{}

func (staleFenceRetryableError) Error() string   { return "stale fence proof: retryable failure" }
func (staleFenceRetryableError) Retryable() bool { return true }

// staleFenceFixture holds one disposable database, a projector queue on a
// test clock, and the ingestion store the re-open paths run through.
type staleFenceFixture struct {
	t     *testing.T
	db    *sql.DB
	clock time.Time
	queue ProjectorQueue
	store IngestionStore
}

// newStaleFenceFixture opens a cloned disposable database (it skips without a
// DSN) and a queue whose lease owner is the one literal every worker shares.
func newStaleFenceFixture(t *testing.T) *staleFenceFixture {
	t.Helper()
	database := openClaimDeadlockProofDB(t, claimMaintenanceProofDSN(t), 6)
	f := &staleFenceFixture{t: t, db: database, clock: time.Now().UTC(), store: NewIngestionStore(SQLDB{DB: database})}
	f.queue = NewProjectorQueue(SQLDB{DB: database}, "projector", time.Minute)
	f.queue.Now = func() time.Time { return f.clock }
	f.queue.MaxAttempts = 3
	return f
}

// seedGeneration inserts a scope and one generation with a fixed hint and
// commit, and the pre-parse identity when it is not empty.
func (f *staleFenceFixture) seedGeneration(scopeID, generationID, status, identity string) {
	f.t.Helper()
	seedClaimMaintenanceScopes(f.t, f.db, scopeID)
	payload := "{}"
	if identity != "" {
		payload = fmt.Sprintf(`{"preparse_identity":%q}`, identity)
	}
	if _, err := f.db.Exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status,
    freshness_hint, source_commit_sha, is_delta, payload, activated_at)
VALUES ($1, $2, 'push', now(), now(), $3, 'h1', 'c1', false, $4::jsonb,
    CASE WHEN $3 = 'active' THEN now() END)`, generationID, scopeID, status, payload); err != nil {
		f.t.Fatalf("insert generation %s: %v", generationID, err)
	}
	if status == "active" {
		if _, err := f.db.Exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
			scopeID, generationID); err != nil {
			f.t.Fatalf("set active pointer %s: %v", scopeID, err)
		}
	}
}

// claim claims the next projector row and fails the test when none is ready.
func (f *staleFenceFixture) claim(label string) projector.ScopeGenerationWork {
	f.t.Helper()
	work, ok, err := f.queue.Claim(context.Background())
	if err != nil || !ok {
		f.t.Fatalf("%s: claim ok=%v err=%v, want a claim", label, ok, err)
	}
	return work
}

// refinalize runs the rebuild re-enqueue for one scope generation in its own
// transaction, as RecoveryStore.RefinalizeScopeProjections does.
func (f *staleFenceFixture) refinalize(scopeID, generationID string) {
	f.t.Helper()
	if err := f.refinalizeErr(scopeID, generationID); err != nil {
		f.t.Fatal(err)
	}
}

// refinalizeErr is refinalize returning its error, for use off the test
// goroutine.
func (f *staleFenceFixture) refinalizeErr(scopeID, generationID string) error {
	ctx := context.Background()
	tx, err := SQLDB{DB: f.db}.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin refinalize: %w", err)
	}
	var generations reset.Generations
	generations.AppendSelected(scopeID, generationID, false)
	if _, err := reset.EnqueueProjectorWork(ctx, resetQueryer{Transaction: tx}, generations, time.Now().UTC()); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("refinalize %s: %w", generationID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refinalize: %w", err)
	}
	return nil
}

// reopenVariant is one active-generation re-open writer: the store re-open
// (hint-fenced), the skipped-parse re-open (identity-fenced) and the
// first-sweep stamp re-open. seedIdentity is the stored identity each needs.
type reopenVariant struct {
	name         string
	seedIdentity string
	reopen       func(f *staleFenceFixture, scopeID, generationID string) string
}

var staleFenceReopenVariants = []reopenVariant{
	{name: "store_reopen", reopen: func(f *staleFenceFixture, scopeID, generationID string) string {
		reason, err := f.store.reprojectActiveGeneration(context.Background(), workflow.ClaimMutation{}, false,
			scope.IngestionScope{ScopeID: scopeID},
			scope.ScopeGeneration{ScopeID: scopeID, GenerationID: generationID, ReconcileReason: "interval_elapsed"},
			backfill.UnchangedGenerationCandidate{GenerationID: generationID, FreshnessHint: "h1", SourceCommit: "c1"})
		if err != nil {
			f.t.Fatalf("store re-open: %v", err)
		}
		return reason
	}},
	{name: "by_identity", seedIdentity: "id1", reopen: func(f *staleFenceFixture, scopeID, generationID string) string {
		reason, err := f.store.ReprojectActiveGeneration(context.Background(), scope.ActiveReprojection{
			ScopeID: scopeID, GenerationID: generationID, CommitSHA: "c1", PreparseIdentity: "id1", Reason: "interval_elapsed",
		})
		if err != nil {
			f.t.Fatalf("by-identity re-open: %v", err)
		}
		return reason
	}},
	{name: "stamp", reopen: func(f *staleFenceFixture, scopeID, generationID string) string {
		reason, err := f.store.StampActiveGeneration(context.Background(), scope.ActiveReprojection{
			ScopeID: scopeID, GenerationID: generationID, CommitSHA: "c1", PreparseIdentity: "id1", Reason: "interval_elapsed",
		})
		if err != nil {
			f.t.Fatalf("stamp re-open: %v", err)
		}
		return reason
	}},
}

// staleFenceOp is one write a stale holder can attempt.
type staleFenceOp struct {
	name string
	run  func(f *staleFenceFixture, work projector.ScopeGenerationWork) error
}

var staleFenceOps = []staleFenceOp{
	{"heartbeat", func(f *staleFenceFixture, w projector.ScopeGenerationWork) error {
		return f.queue.Heartbeat(context.Background(), w)
	}},
	{"write_marker", func(f *staleFenceFixture, w projector.ScopeGenerationWork) error {
		return f.queue.MarkProjectionWriteStarted(context.Background(), w)
	}},
	{"retry_fail", func(f *staleFenceFixture, w projector.ScopeGenerationWork) error {
		return f.queue.Fail(context.Background(), w, staleFenceRetryableError{})
	}},
	{"dead_letter_fail", func(f *staleFenceFixture, w projector.ScopeGenerationWork) error {
		return f.queue.Fail(context.Background(), w, errors.New("stale fence proof: terminal failure"))
	}},
	{"ack", func(f *staleFenceFixture, w projector.ScopeGenerationWork) error {
		return f.queue.Ack(context.Background(), w, projectorruntime.Result{})
	}},
}

// staleFenceScenario builds one trace on a fresh scope and returns the stale
// holder and the current holder of the claim the trace ends on.
type staleFenceScenario func(f *staleFenceFixture, scopeID string) (stale, current projector.ScopeGenerationWork, currentRow string)

// reprojectScenario is trace F1a: w1 claims, its lease lapses, w2 reclaims and
// acks, a re-open makes the row pending again, and w3 claims it.
func reprojectScenario(variant reopenVariant) staleFenceScenario {
	return func(f *staleFenceFixture, scopeID string) (projector.ScopeGenerationWork, projector.ScopeGenerationWork, string) {
		generationID := scopeID + "-g"
		f.seedGeneration(scopeID, generationID, "pending", variant.seedIdentity)
		if err := f.queue.Enqueue(context.Background(), scopeID, generationID); err != nil {
			f.t.Fatalf("enqueue: %v", err)
		}
		w1 := f.claim("w1")
		f.clock = f.clock.Add(2 * time.Minute) // w1 stalls past its 1m lease
		w2 := f.claim("w2 reclaim")
		if err := f.queue.Ack(context.Background(), w2, projectorruntime.Result{}); err != nil {
			f.t.Fatalf("w2 ack: %v", err)
		}
		if reason := variant.reopen(f, scopeID, generationID); reason != telemetry.RefreshSkipReasonReconcileReprojected {
			f.t.Fatalf("%s re-open reason = %q, want %q", variant.name, reason, telemetry.RefreshSkipReasonReconcileReprojected)
		}
		f.clock = time.Now().UTC().Add(3 * time.Minute) // past the re-open's visible_at
		return w1, f.claim("w3"), projectorWorkItemID(scopeID, generationID)
	}
}

// refinalizeLiveScenario is trace F1b: wA holds a live lease on the refinalize
// row, a rerun re-enqueues it, and wB claims it. No lease lapses.
func refinalizeLiveScenario(f *staleFenceFixture, scopeID string) (projector.ScopeGenerationWork, projector.ScopeGenerationWork, string) {
	generationID := scopeID + "-g"
	f.seedGeneration(scopeID, generationID, "active", "")
	f.refinalize(scopeID, generationID)
	f.clock = time.Now().UTC().Add(time.Second)
	wA := f.claim("wA")
	f.refinalize(scopeID, generationID)
	f.clock = time.Now().UTC().Add(time.Second)
	return wA, f.claim("wB"), "refinalize_" + scopeID + "_" + generationID
}

// siblingScenario is trace F1c: H claims the canonical row, X reclaims and
// acks it, a refinalize creates the sibling refinalize_ row of the same scope
// generation, and Y claims the sibling at the attempt H holds.
func siblingScenario(f *staleFenceFixture, scopeID string) (projector.ScopeGenerationWork, projector.ScopeGenerationWork, string) {
	generationID := scopeID + "-g"
	f.seedGeneration(scopeID, generationID, "pending", "")
	if err := f.queue.Enqueue(context.Background(), scopeID, generationID); err != nil {
		f.t.Fatalf("enqueue: %v", err)
	}
	h := f.claim("H")
	f.clock = f.clock.Add(2 * time.Minute)
	x := f.claim("X reclaim")
	if err := f.queue.Ack(context.Background(), x, projectorruntime.Result{}); err != nil {
		f.t.Fatalf("X ack: %v", err)
	}
	f.refinalize(scopeID, generationID)
	f.clock = time.Now().UTC().Add(time.Second)
	return h, f.claim("Y"), "refinalize_" + scopeID + "_" + generationID
}

// currentHolderRow reads the row the current holder claimed.
func (f *staleFenceFixture) currentHolderRow(workItemID string) (status string, attempt int, owner sql.NullString) {
	f.t.Helper()
	if err := f.db.QueryRow(`SELECT status, attempt_count, lease_owner FROM fact_work_items WHERE work_item_id = $1`,
		workItemID).Scan(&status, &attempt, &owner); err != nil {
		f.t.Fatalf("read %s: %v", workItemID, err)
	}
	return status, attempt, owner
}

// runStaleFenceCells runs every stale operation against scenario, one fresh
// scope per operation. The stale write must be rejected with
// ErrProjectorClaimRejected and leave the current holder's row claimed at its
// attempt; the current holder's Heartbeat and Ack must then succeed.
func runStaleFenceCells(t *testing.T, f *staleFenceFixture, name string, scenario staleFenceScenario) {
	t.Helper()
	ctx := context.Background()
	for _, op := range staleFenceOps {
		scopeID := fmt.Sprintf("f1-%s-%s-%d", name, op.name, time.Now().UnixNano())
		stale, current, currentRow := scenario(f, scopeID)
		if err := op.run(f, stale); !errors.Is(err, ErrProjectorClaimRejected) {
			t.Errorf("%s/%s: stale holder (attempt %d) error = %v, want ErrProjectorClaimRejected",
				name, op.name, stale.AttemptCount, err)
		}
		status, attempt, owner := f.currentHolderRow(currentRow)
		if (status != "claimed" && status != "running") || attempt != current.AttemptCount || owner.String != "projector" {
			t.Errorf("%s/%s: current holder's row after the stale %s = (%s, attempt %d, owner %q), want claimed or running at attempt %d",
				name, op.name, op.name, status, attempt, owner.String, current.AttemptCount)
			continue
		}
		if err := f.queue.Heartbeat(ctx, current); err != nil {
			t.Errorf("%s/%s: current holder heartbeat = %v, want nil", name, op.name, err)
		}
		if err := f.queue.Ack(ctx, current, projectorruntime.Result{}); err != nil {
			t.Errorf("%s/%s: current holder ack = %v, want nil", name, op.name, err)
		}
	}
}

// TestProjectorStaleHolderRejectedAfterReprojectLive is trace F1a for the
// store, skipped-parse and stamp re-opens.
func TestProjectorStaleHolderRejectedAfterReprojectLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	for _, variant := range staleFenceReopenVariants {
		runStaleFenceCells(t, f, variant.name, reprojectScenario(variant))
	}
}

// TestProjectorStaleHolderRejectedAfterRefinalizeRerunLive is trace F1b: a
// refinalize rerun under a live lease must not let the displaced holder keep
// writing.
func TestProjectorStaleHolderRejectedAfterRefinalizeRerunLive(t *testing.T) {
	runStaleFenceCells(t, newStaleFenceFixture(t), "refinalize_rerun", refinalizeLiveScenario)
}

// TestProjectorStaleHolderRejectedOnSiblingRowLive is trace F1c: no row's
// attempt_count is lowered, and the stale canonical holder must still not
// write through the sibling refinalize_ row claimed at the same attempt.
func TestProjectorStaleHolderRejectedOnSiblingRowLive(t *testing.T) {
	runStaleFenceCells(t, newStaleFenceFixture(t), "sibling", siblingScenario)
}
