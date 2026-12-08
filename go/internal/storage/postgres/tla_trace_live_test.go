// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12387 disposable PostgreSQL proof that the reducer and projector queues emit canonical TLA+ trace records for claim, heartbeat, expire, takeover, stale-refusal, ack, fail, and ingest transitions whose observed post-states match the TraceReducerLease and TraceProjectorGeneration models; isolated disposable databases; both tests passed in about 5 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestReducerLeaseTLATraceLive drives the reducer queue through claim,
// heartbeat, lease expiry, takeover, a refused stale heartbeat, ack, and a
// fail on a second row, recording each observed statement outcome for
// TraceReducerLease validation (#12387). The in-memory records are asserted
// exactly here; scripts/verify-formal-specs.sh --trace-validate checks the
// same emission against the TLA+ model when ESHU_TLA_TRACE_OUT is set.
func TestReducerLeaseTLATraceLive(t *testing.T) {
	database, ctx := refinalizeRebuildResetLiveDB(t)
	suffix := testSuffix(t)
	scopeID, generationID, _ := refinalizeResetScope(t, ctx, database, suffix)
	fixedNow := time.Now().UTC().Truncate(time.Microsecond).Add(5 * time.Second)
	workItemID := seedClaimTokenDeploymentWork(t, ctx, database, scopeID, generationID, "tla-trace", fixedNow)

	queue := NewReducerQueue(SQLDB{DB: database}, "tla-trace-worker", time.Minute)
	queue.ClaimDomain = reducer.DomainDeploymentMapping
	queue.Now = func() time.Time { return fixedNow }
	rec := newTLATraceRecorder(t, "TraceReducerLease")
	emit := func(action, worker, id string, accepted bool) {
		t.Helper()
		state := readClaimTokenWorkState(t, ctx, database, id)
		rec.emitReducer(action, worker, id, state.status, state.lastAttemptAt, accepted)
	}

	stale := claimTokenClaimOne(t, ctx, queue)
	if stale.IntentID != workItemID {
		t.Fatalf("claim intent = %q, want %q", stale.IntentID, workItemID)
	}
	emit("claim", "w1", workItemID, true)

	if err := queue.Heartbeat(ctx, stale); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	emit("heartbeat", "w1", workItemID, true)

	expireClaimTokenLease(t, ctx, database, workItemID)
	emit("expire", "none", workItemID, true)

	current := claimTokenClaimOne(t, ctx, queue)
	if current.IntentID != workItemID {
		t.Fatalf("takeover intent = %q, want %q", current.IntentID, workItemID)
	}
	emit("claim", "w2", workItemID, true)

	if err := queue.Heartbeat(ctx, stale); !errors.Is(err, ErrReducerClaimRejected) {
		t.Fatalf("stale heartbeat error = %v, want ErrReducerClaimRejected", err)
	}
	emit("heartbeat", "w1", workItemID, false)

	if err := queue.Ack(ctx, current, reducercontract.Result{}); err != nil {
		t.Fatalf("ack: %v", err)
	}
	emit("ack", "w2", workItemID, true)

	secondID := seedClaimTokenDeploymentWork(t, ctx, database, scopeID, generationID, "tla-trace-fail", fixedNow)
	second := claimTokenClaimOne(t, ctx, queue)
	if second.IntentID != secondID {
		t.Fatalf("second claim intent = %q, want %q", second.IntentID, secondID)
	}
	emit("claim", "w1", secondID, true)
	if err := queue.Fail(ctx, second, errors.New("permanent reducer failure")); err != nil {
		t.Fatalf("fail: %v", err)
	}
	failState := readClaimTokenWorkState(t, ctx, database, secondID)
	failAction := map[string]string{"retrying": "retry", "dead_letter": "fail"}[failState.status]
	if failAction == "" {
		t.Fatalf("fail outcome status = %q, want retrying or dead_letter", failState.status)
	}
	emit(failAction, "w1", secondID, true)

	want := []tlaReducerTraceRecord{
		{Spec: "TraceReducerLease", Seq: 1, Action: "claim", Worker: "w1", Row: "r1", Status: "claimed", Tok: 1, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 2, Action: "heartbeat", Worker: "w1", Row: "r1", Status: "claimed", Tok: 1, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 3, Action: "expire", Worker: "none", Row: "r1", Status: "claimed", Tok: 1, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 4, Action: "claim", Worker: "w2", Row: "r1", Status: "claimed", Tok: 2, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 5, Action: "heartbeat", Worker: "w1", Row: "r1", Status: "claimed", Tok: 2, Accepted: false},
		{Spec: "TraceReducerLease", Seq: 6, Action: "ack", Worker: "w2", Row: "r1", Status: "succeeded", Tok: 2, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 7, Action: "claim", Worker: "w1", Row: "r2", Status: "claimed", Tok: 1, Accepted: true},
		{Spec: "TraceReducerLease", Seq: 8, Action: failAction, Worker: "w1", Row: "r2", Status: failState.status, Tok: 1, Accepted: true},
	}
	if got := rec.reducerRecords(); !reflect.DeepEqual(got, want) {
		t.Fatalf("reducer trace records:\n got: %+v\nwant: %+v", got, want)
	}
	if rec.path != "" {
		t.Logf("reducer NDJSON trace written to %s; validate with: bash scripts/verify-formal-specs.sh --trace-validate TraceReducerLease %s", rec.path, rec.path)
	}
}

// TestProjectorGenerationTLATraceLive drives claim, heartbeat, and ack on
// one generation, then ingests, claims, and acks a newer generation (whose
// ack supersedes the first), recording each observed statement outcome for
// TraceProjectorGeneration validation (#12387).
func TestProjectorGenerationTLATraceLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "tla_trace_projector",
		"set ESHU_POSTGRES_DSN to run the projector TLA trace proof")
	scopeID := "tla-trace-scope"
	gen1, gen2 := "tla-trace-gen-1", "tla-trace-gen-2"
	seedClaimMaintenanceScopes(t, database, scopeID)
	seedTLATraceProjectorWork(t, ctx, database, scopeID, gen1, time.Hour)

	queue := NewProjectorQueue(SQLDB{DB: database}, "tla-trace-worker", time.Minute)
	rec := newTLATraceRecorder(t, "TraceProjectorGeneration")
	emit := func(action, worker, generationID string, accepted bool) {
		t.Helper()
		status, gstatus, attempt, fence := readTLATraceProjectorState(t, ctx, database, scopeID, generationID)
		rec.emitProjector(action, worker, generationID, status, gstatus, attempt, fence, accepted)
	}

	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("claim gen1: ok=%v err=%v", ok, err)
	}
	if work.Generation.GenerationID != gen1 {
		t.Fatalf("claim generation = %q, want %q", work.Generation.GenerationID, gen1)
	}
	emit("claim", "w1", gen1, true)

	if err := queue.Heartbeat(ctx, work); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	emit("heartbeat", "w1", gen1, true)

	if err := queue.Ack(ctx, work, runtime.Result{}); err != nil {
		t.Fatalf("ack gen1: %v", err)
	}
	emit("ack", "w1", gen1, true)

	seedTLATraceProjectorWork(t, ctx, database, scopeID, gen2, time.Minute)
	emit("ingest", "none", gen2, true)

	work2, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("claim gen2: ok=%v err=%v", ok, err)
	}
	if work2.Generation.GenerationID != gen2 {
		t.Fatalf("claim generation = %q, want %q", work2.Generation.GenerationID, gen2)
	}
	emit("claim", "w1", gen2, true)

	if err := queue.Ack(ctx, work2, runtime.Result{}); err != nil {
		t.Fatalf("ack gen2: %v", err)
	}
	emit("ack", "w1", gen2, true)

	if _, g1Status, _, _ := readTLATraceProjectorState(t, ctx, database, scopeID, gen1); g1Status != "superseded" {
		t.Fatalf("gen1 generation status after gen2 ack = %q, want superseded", g1Status)
	}

	want := []tlaProjectorTraceRecord{
		{Spec: "TraceProjectorGeneration", Seq: 1, Action: "claim", Worker: "w1", Gen: "g1", Status: "claimed", GStatus: "pending", Attempt: 1, Fence: 1, Accepted: true},
		{Spec: "TraceProjectorGeneration", Seq: 2, Action: "heartbeat", Worker: "w1", Gen: "g1", Status: "claimed", GStatus: "pending", Attempt: 1, Fence: 1, Accepted: true},
		{Spec: "TraceProjectorGeneration", Seq: 3, Action: "ack", Worker: "w1", Gen: "g1", Status: "succeeded", GStatus: "active", Attempt: 1, Fence: 1, Accepted: true},
		{Spec: "TraceProjectorGeneration", Seq: 4, Action: "ingest", Worker: "none", Gen: "g2", Status: "pending", GStatus: "pending", Attempt: 0, Fence: 1, Accepted: true},
		{Spec: "TraceProjectorGeneration", Seq: 5, Action: "claim", Worker: "w1", Gen: "g2", Status: "claimed", GStatus: "pending", Attempt: 1, Fence: 2, Accepted: true},
		{Spec: "TraceProjectorGeneration", Seq: 6, Action: "ack", Worker: "w1", Gen: "g2", Status: "succeeded", GStatus: "active", Attempt: 1, Fence: 2, Accepted: true},
	}
	if got := rec.projectorRecords(); !reflect.DeepEqual(got, want) {
		t.Fatalf("projector trace records:\n got: %+v\nwant: %+v", got, want)
	}
	if rec.path != "" {
		t.Logf("projector NDJSON trace written to %s; validate with: bash scripts/verify-formal-specs.sh --trace-validate TraceProjectorGeneration %s", rec.path, rec.path)
	}
}

// seedTLATraceProjectorWork inserts one pending generation and its pending
// projector row with attempt_count 0, so observed attempt values align with
// the model's Init. age orders the generations (g1 older than g2).
func seedTLATraceProjectorWork(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string, age time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(-age)
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'push', $3, $3, 'pending')`, generationID, scopeID, at); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, visible_at, payload, created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', 'pending', 0, $4,
          '{}'::jsonb, $4, $4, $4)`,
		projectorWorkItemID(scopeID, generationID), scopeID, generationID, at); err != nil {
		t.Fatalf("insert projector work %s: %v", generationID, err)
	}
}

// readTLATraceProjectorState reads the observed post-statement projector
// state the trace record must reproduce.
func readTLATraceProjectorState(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) (status, gstatus string, attempt int, fence int64) {
	t.Helper()
	if err := database.QueryRowContext(ctx, `
SELECT status, attempt_count FROM fact_work_items WHERE work_item_id = $1`,
		projectorWorkItemID(scopeID, generationID)).Scan(&status, &attempt); err != nil {
		t.Fatalf("read projector work %s: %v", generationID, err)
	}
	if err := database.QueryRowContext(ctx, `
SELECT status FROM scope_generations WHERE generation_id = $1`, generationID).Scan(&gstatus); err != nil {
		t.Fatalf("read generation %s: %v", generationID, err)
	}
	if err := database.QueryRowContext(ctx, `
SELECT fence FROM projector_scope_claim_fences WHERE scope_id = $1`, scopeID).Scan(&fence); err != nil {
		t.Fatalf("read scope claim fence %s: %v", scopeID, err)
	}
	return status, gstatus, attempt, fence
}
