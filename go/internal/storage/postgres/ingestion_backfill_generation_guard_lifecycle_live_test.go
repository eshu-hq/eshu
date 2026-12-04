// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7978 disposable PostgreSQL 18 proof of the reconcile re-projection lifecycle (rulings a9-117, a9-120): a live lease is left alone with no request stamp, a dead-lettered re-projection keeps the active generation and its scope pointer, and a pending same-identity snapshot stores nothing while a failed one stores; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

// Live lifecycle proofs for the #7978 reconcile re-projection (rulings a9-117
// and a9-120) on a disposable PostgreSQL database
// (ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN). They reuse the reprojectProof
// harness from ingestion_backfill_generation_guard_reproject_live_test.go.

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReconcileReopenSkipsLiveLeaseWithoutStampLive (a9-117 d8): the active
// generation's projector row is held under a live lease (a zombie heal or a
// liveness re-drive is running it). The reconcile stores nothing, leaves the
// lease alone, and writes no reconcile_requested_at, so it cannot keep the
// scope fresh on a run it did not start.
func TestReconcileReopenSkipsLiveLeaseWithoutStampLive(t *testing.T) {
	telemetry.ResetSkippedRefreshCountForTesting()
	t.Cleanup(telemetry.ResetSkippedRefreshCountForTesting)
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items
SET status = 'running', lease_owner = 'other-worker', claim_until = now() + interval '5 minutes', attempt_count = 2
WHERE stage = 'projector' AND generation_id = 'gen-a'`); err != nil {
		t.Fatalf("lease gen-a: %v", err)
	}
	before := p.rowCounts()

	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))

	if got := telemetry.SkippedRefreshCountByReason(telemetry.RefreshSkipReasonReconcileReprojectionPending); got != 1 {
		t.Fatalf("reconcile_reprojection_pending skips = %d, want 1", got)
	}
	status, reopens, owner, attempts := p.workRowAttempts("gen-a")
	if status != "running" || reopens != 0 || owner.String != "other-worker" || attempts != 2 {
		t.Fatalf("gen-a work = %s reopens=%d owner=%v attempts=%d, want the live lease untouched", status, reopens, owner, attempts)
	}
	state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
	if err != nil || !state.ReconcileRequestedAt.IsZero() {
		t.Fatalf("ReconcileRequestedAt = %v (%v), want none", state.ReconcileRequestedAt, err)
	}
	if after := p.rowCounts(); after["scope_generations"] != before["scope_generations"] || after["fact_records"] != before["fact_records"] {
		t.Fatalf("rows %v -> %v, want unchanged", before, after)
	}
}

// TestReconcileReprojectionDeadLetterKeepsActiveGenerationLive (a9-117 Q4):
// a dead-lettered re-projection of the active generation leaves it active and
// keeps the scope's pointer. It stamps reconcile_dead_lettered_at, the sweep
// reads it, and the stale reconcile that follows stores a generation.
func TestReconcileReprojectionDeadLetterKeepsActiveGenerationLive(t *testing.T) {
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))

	queue := NewProjectorQueue(SQLDB{DB: p.db}, "proof-worker", time.Minute)
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok || work.Generation.GenerationID != "gen-a" {
		t.Fatalf("claim = %v ok=%v err=%v, want gen-a", work.Generation.GenerationID, ok, err)
	}
	if err := queue.Fail(ctx, work, errors.New("proof: non-retryable re-projection failure")); err != nil {
		t.Fatalf("fail gen-a re-projection: %v", err)
	}

	var generationStatus, scopeStatus string
	var pointer sql.NullString
	if err := p.db.QueryRowContext(ctx, `
SELECT generation.status, scope.status, scope.active_generation_id
FROM scope_generations AS generation
JOIN ingestion_scopes AS scope ON scope.scope_id = generation.scope_id
WHERE generation.generation_id = 'gen-a'`).Scan(&generationStatus, &scopeStatus, &pointer); err != nil {
		t.Fatalf("read gen-a after dead letter: %v", err)
	}
	if generationStatus != "active" || scopeStatus != "active" || pointer.String != "gen-a" {
		t.Fatalf("after dead letter generation=%s scope=%s pointer=%v; want active, active, gen-a", generationStatus, scopeStatus, pointer)
	}
	if status, _, _ := p.workRow("gen-a"); status != "dead_letter" {
		t.Fatalf("gen-a work = %s, want dead_letter", status)
	}
	state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
	if err != nil {
		t.Fatalf("FullReconcileState: %v", err)
	}
	if state.ReconcileDeadLetteredAt.Before(state.ReconcileRequestedAt) || state.ReconcileRequestedAt.IsZero() {
		t.Fatalf("request=%v dead letter=%v, want a dead letter at or after the request", state.ReconcileRequestedAt, state.ReconcileDeadLetteredAt)
	}

	before := p.rowCounts()
	p.commit(p.generation("gen-heal", "hint-a", "sha-a", scope.ReconcileReasonRequestStale))
	after := p.rowCounts()
	if after["scope_generations"] != before["scope_generations"]+1 || after["fact_records"] != before["fact_records"]+p.facts {
		t.Fatalf("stale reconcile rows %v -> %v, want one stored generation and %d facts", before, after, p.facts)
	}
}

// TestPendingSameIdentitySkipsAndFailedStoresLive (a9-120 §7.1): a snapshot
// equal to a generation still pending stores nothing, because that generation
// is already queued. The same snapshot against a failed generation stores a
// new one: that is the retry.
func TestPendingSameIdentitySkipsAndFailedStoresLive(t *testing.T) {
	telemetry.ResetSkippedRefreshCountForTesting()
	t.Cleanup(telemetry.ResetSkippedRefreshCountForTesting)
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-b", "hint-b", "sha-b", ""))
	p.project()
	p.commit(p.generation("gen-x", "hint-x", "sha-x", ""))

	before := p.rowCounts()
	p.commit(p.generation("gen-x-again", "hint-x", "sha-x", "reconcile_in_flight_expired"))
	if after := p.rowCounts(); after["scope_generations"] != before["scope_generations"] || after["fact_records"] != before["fact_records"] {
		t.Fatalf("rows %v -> %v against a pending match, want unchanged", before, after)
	}
	if got := telemetry.SkippedRefreshCountByReason(telemetry.RefreshSkipReasonPendingSameIdentity); got != 1 {
		t.Fatalf("pending_same_identity skips = %d, want 1", got)
	}

	if _, err := p.db.ExecContext(ctx, `UPDATE scope_generations SET status = 'failed' WHERE generation_id = 'gen-x'`); err != nil {
		t.Fatalf("fail gen-x: %v", err)
	}
	p.commit(p.generation("gen-x-retry", "hint-x", "sha-x", "retry_after_unprojected"))
	if after := p.rowCounts(); after["scope_generations"] != before["scope_generations"]+1 || after["fact_records"] != before["fact_records"]+p.facts {
		t.Fatalf("rows %v -> %v against a failed match, want one stored generation", before, after)
	}
}

// proofRetryableError is a retryable projector failure for the live proofs.
type proofRetryableError struct{}

func (proofRetryableError) Error() string   { return "proof: retryable re-projection failure" }
func (proofRetryableError) Retryable() bool { return true }

// TestReconcileReopenResetsAttemptsSoRetryRetriesLive (lead ask on a9-117
// Q4, amended by #11185): a succeeded row whose attempt_count reached 2 keeps
// 2 with replay baseline 2, so the re-projection's first retryable failure
// retries instead of dead-lettering, and the claim fence never goes down.
func TestReconcileReopenResetsAttemptsSoRetryRetriesLive(t *testing.T) {
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items SET attempt_count = 2
WHERE stage = 'projector' AND generation_id = 'gen-a'`); err != nil {
		t.Fatalf("age gen-a attempts: %v", err)
	}
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
	if status, _, _, attempts := p.workRowAttempts("gen-a"); status != "pending" || attempts != 2 {
		t.Fatalf("gen-a work = %s attempts=%d, want pending attempts=2", status, attempts)
	}
	queue := NewProjectorQueue(SQLDB{DB: p.db}, "proof-worker", time.Minute)
	queue.MaxAttempts = 3
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok || work.AttemptCount != 3 || work.ReplayAttemptBaseline != 2 {
		t.Fatalf("claim = attempt %d baseline %d ok=%v err=%v, want attempt 3 baseline 2",
			work.AttemptCount, work.ReplayAttemptBaseline, ok, err)
	}
	if err := queue.Fail(ctx, work, proofRetryableError{}); err != nil {
		t.Fatalf("fail retryable: %v", err)
	}
	if status, _, _, _ := p.workRowAttempts("gen-a"); status != "retrying" {
		t.Fatalf("gen-a work after a retryable failure = %s, want retrying", status)
	}
}

// TestReconcileReopenResetsReplayBaselineLive is the behavioral proof of
// decision 5 of the #11182 ruling on the reconcile re-open, as amended by
// #11185: a replayed row (baseline 3) that succeeded at attempt 4 and is
// re-opened keeps attempt_count 4 and takes replay_attempt_baseline 4, so the
// re-projection gets exactly three projection claims (attempts 5, 6, 7). A
// kept baseline 3 would grant one claim fewer; a lowered count would reuse
// the claim fence.
func TestReconcileReopenResetsReplayBaselineLive(t *testing.T) {
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items
SET status = 'dead_letter', attempt_count = 3, failure_class = 'retry_exhausted'
WHERE stage = 'projector' AND generation_id = 'gen-a'`); err != nil {
		t.Fatalf("dead-letter gen-a work: %v", err)
	}
	replayed, err := NewRecoveryStore(SQLDB{DB: p.db}).ReplayFailedWorkItems(ctx,
		recovery.ReplayFilter{Stage: recovery.StageProjector, ScopeIDs: []string{p.scope.ScopeID}}, time.Now().UTC())
	if err != nil || replayed.Replayed != 1 {
		t.Fatalf("replay gen-a = %+v (%v), want one row", replayed, err)
	}
	queue := NewProjectorQueue(SQLDB{DB: p.db}, "proof-worker", time.Minute)
	queue.MaxAttempts = 3
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok || work.AttemptCount != 4 || work.ReplayAttemptBaseline != 3 {
		t.Fatalf("replayed claim = attempt %d baseline %d ok=%v err=%v, want 4 and 3",
			work.AttemptCount, work.ReplayAttemptBaseline, ok, err)
	}
	if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
		t.Fatalf("ack replayed gen-a: %v", err)
	}
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
	var status string
	var attempts, baseline int
	readRow := func() {
		t.Helper()
		if err := p.db.QueryRowContext(ctx, `SELECT status, attempt_count, replay_attempt_baseline
FROM fact_work_items WHERE stage = 'projector' AND generation_id = 'gen-a'`).Scan(&status, &attempts, &baseline); err != nil {
			t.Fatalf("read gen-a work: %v", err)
		}
	}
	readRow()
	if status != "pending" || attempts != 4 || baseline != 4 {
		t.Fatalf("re-opened gen-a work = %s attempt %d baseline %d, want pending, 4, 4", status, attempts, baseline)
	}
	for claim := 1; claim <= 3; claim++ {
		if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items SET visible_at = now(), next_attempt_at = NULL
WHERE stage = 'projector' AND generation_id = 'gen-a' AND status = 'retrying'`); err != nil {
			t.Fatalf("make gen-a visible: %v", err)
		}
		work, ok, err := queue.Claim(ctx)
		if err != nil || !ok || work.AttemptCount != 4+claim {
			t.Fatalf("claim %d = attempt %d ok=%v err=%v, want attempt %d", claim, work.AttemptCount, ok, err, 4+claim)
		}
		if err := queue.Fail(ctx, work, proofRetryableError{}); err != nil {
			t.Fatalf("fail retryable: %v", err)
		}
		readRow()
		if want := map[bool]string{true: "dead_letter", false: "retrying"}[claim == 3]; status != want {
			t.Fatalf("after projection claim %d gen-a work = %s, want %s (exactly three claims)", claim, status, want)
		}
	}
}

// TestReconcileReopenOfDeadLetterIsBoundedLive (PR #7997 review): a
// dead_letter row on the active generation that no reconcile request covers
// (a #7209 heal or liveness re-drive dead-lettered it) is re-opened by the next
// sweep reconcile with its attempt_count kept and the replay baseline set to it
// (#11185), so a retryable failure retries. When
// that run dead-letters again, the dead letter is at or after the re-open's
// request, so the sweep decides reconcile_request_stale and the store mints a
// generation; the same row is not re-opened again. At most MaxAttempts tries
// per such re-open.
func TestReconcileReopenOfDeadLetterIsBoundedLive(t *testing.T) {
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items SET status = 'dead_letter', attempt_count = 3
WHERE stage = 'projector' AND generation_id = 'gen-a'`); err != nil {
		t.Fatalf("dead-letter gen-a work: %v", err)
	}
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
	queue := NewProjectorQueue(SQLDB{DB: p.db}, "proof-worker", time.Minute)
	queue.MaxAttempts = 3
	for attempt := 1; ; attempt++ {
		if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items SET visible_at = now(), next_attempt_at = NULL
WHERE stage = 'projector' AND generation_id = 'gen-a' AND status = 'retrying'`); err != nil {
			t.Fatalf("make gen-a visible: %v", err)
		}
		work, ok, err := queue.Claim(ctx)
		if err != nil || !ok || work.AttemptCount != 3+attempt {
			t.Fatalf("claim %d = attempt %d ok=%v err=%v, want attempt %d", attempt, work.AttemptCount, ok, err, 3+attempt)
		}
		if err := queue.Fail(ctx, work, proofRetryableError{}); err != nil {
			t.Fatalf("fail retryable: %v", err)
		}
		status, _, _, _ := p.workRowAttempts("gen-a")
		if attempt < queue.MaxAttempts {
			if status != "retrying" {
				t.Fatalf("after attempt %d gen-a work = %s, want retrying", attempt, status)
			}
			continue
		}
		if status != "dead_letter" {
			t.Fatalf("after attempt %d gen-a work = %s, want dead_letter (the cap still applies)", attempt, status)
		}
		break
	}
	state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
	if err != nil || state.ReconcileRequestedAt.IsZero() || state.ReconcileDeadLetteredAt.Before(state.ReconcileRequestedAt) {
		t.Fatalf("request=%v dead letter=%v (%v), want a dead letter at or after the request (decide: reconcile_request_stale)",
			state.ReconcileRequestedAt, state.ReconcileDeadLetteredAt, err)
	}
	before := p.rowCounts()
	p.commit(p.generation("gen-stale", "hint-a", "sha-a", scope.ReconcileReasonRequestStale))
	after := p.rowCounts()
	if after["scope_generations"] != before["scope_generations"]+1 || after["fact_records"] != before["fact_records"]+p.facts {
		t.Fatalf("stale reconcile rows %v -> %v, want one stored generation and %d facts", before, after, p.facts)
	}
	if _, reopens, _, _ := p.workRowAttempts("gen-a"); reopens != 1 {
		t.Fatalf("gen-a reopens = %d, want 1 (the dead_letter row is not re-opened again)", reopens)
	}
}

// TestStaleReconcileSkipsPendingSameIdentityLive (lead ask reconciling a9-117
// Q3 with a9-120): the stale reason stores a generation only against an
// active match. When the generation it would store already exists as a
// pending generation (the stale full from an earlier cycle), it stores
// nothing, so a stale request can never store one generation per cycle.
func TestStaleReconcileSkipsPendingSameIdentityLive(t *testing.T) {
	p := openReprojectProof(t)
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	before := p.rowCounts()
	p.commit(p.generation("gen-stale-1", "hint-a", "sha-a", scope.ReconcileReasonRequestStale))
	afterFirst := p.rowCounts()
	if afterFirst["scope_generations"] != before["scope_generations"]+1 {
		t.Fatalf("first stale reconcile rows %v -> %v, want one stored generation", before, afterFirst)
	}
	p.commit(p.generation("gen-stale-2", "hint-a", "sha-a", scope.ReconcileReasonRequestStale))
	if afterSecond := p.rowCounts(); afterSecond["scope_generations"] != afterFirst["scope_generations"] || afterSecond["fact_records"] != afterFirst["fact_records"] {
		t.Fatalf("second stale reconcile rows %v -> %v, want unchanged (pending same identity)", afterFirst, afterSecond)
	}
}

// TestReindexStoresUnchangedIdentityLive (ruling a9-125): an explicit reindex
// with the same sha, hint, and version as the active generation stores a new
// generation and its whole fact stream, and counts no skipped refresh.
func TestReindexStoresUnchangedIdentityLive(t *testing.T) {
	for _, reason := range []string{scope.ReconcileReasonReindexRequested, scope.ReconcileReasonRepositoryReindexRequested} {
		t.Run(reason, func(t *testing.T) {
			telemetry.ResetSkippedRefreshCountForTesting()
			t.Cleanup(telemetry.ResetSkippedRefreshCountForTesting)
			p := openReprojectProof(t)
			p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
			p.project()
			before := p.rowCounts()
			p.commit(p.generation("gen-reindex", "hint-a", "sha-a", reason))
			after := p.rowCounts()
			if after["scope_generations"] != before["scope_generations"]+1 || after["fact_records"] != before["fact_records"]+p.facts {
				t.Fatalf("reindex rows %v -> %v, want one stored generation and %d facts", before, after, p.facts)
			}
			if got := telemetry.SkippedRefreshCount(); got != 0 {
				t.Fatalf("skipped refreshes = %d, want 0 for a reindex", got)
			}
			if status, reopens, _ := p.workRow("gen-a"); status != "succeeded" || reopens != 0 {
				t.Fatalf("gen-a work = %s reopens=%d, want untouched", status, reopens)
			}
		})
	}
}

// TestStaleFullActivationReadsFreshLive (lead ask on F1): once the full a
// stale request stored activates, the old generation and its stale stamp are
// superseded, the scope reads fresh on the new full, and the next unchanged
// ordinary sync stores nothing.
func TestStaleFullActivationReadsFreshLive(t *testing.T) {
	telemetry.ResetSkippedRefreshCountForTesting()
	t.Cleanup(telemetry.ResetSkippedRefreshCountForTesting)
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
	staleFull := p.generation("gen-stale", "hint-a", "sha-a", scope.ReconcileReasonRequestStale)
	p.commit(staleFull)
	if got := p.project(); len(got) == 0 || got[len(got)-1] != "gen-stale" {
		t.Fatalf("projected = %v, want gen-stale activated last", got)
	}
	state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
	if err != nil {
		t.Fatalf("FullReconcileState: %v", err)
	}
	// Postgres stores microseconds; the Go ingest time may carry nanoseconds.
	if lag := state.LastProjectedFullAt.Sub(staleFull.IngestedAt.UTC()); !state.ReconcileRequestedAt.IsZero() || lag <= -time.Microsecond || lag >= time.Microsecond {
		t.Fatalf("after the stale full activated: request=%v last=%v, want no request and last=%v",
			state.ReconcileRequestedAt, state.LastProjectedFullAt, staleFull.IngestedAt.UTC())
	}
	before := p.rowCounts()
	p.commit(p.generation("gen-sync", "hint-a", "sha-a", ""))
	if after := p.rowCounts(); after["scope_generations"] != before["scope_generations"] {
		t.Fatalf("unchanged sync after activation rows %v -> %v, want unchanged", before, after)
	}
	if got := telemetry.SkippedRefreshCountByReason(telemetry.RefreshSkipReasonUnchanged); got != 1 {
		t.Fatalf("unchanged skips = %d, want 1", got)
	}
}

// TestReconcileReopenWorkRowShapesLive covers the re-open cells review F9
// listed: a missing work row is inserted pending; an expired lease keeps its
// attempt count, because that run never ended; a dead_letter or legacy failed
// row belongs to a run that ended and gets a new row's budget like a succeeded
// row (PR #7997 review: a carried budget dead-lettered the first retryable
// error), through the replay baseline with its count kept (#11185).
func TestReconcileReopenWorkRowShapesLive(t *testing.T) {
	cases := []struct {
		name         string
		setup        string
		wantAttempts int
	}{
		{"missing row", `DELETE FROM fact_work_items WHERE stage = 'projector' AND generation_id = 'gen-a'`, 0},
		{"expired lease", `UPDATE fact_work_items SET status = 'running', lease_owner = 'gone', attempt_count = 2,
		    claim_until = now() - interval '1 minute' WHERE stage = 'projector' AND generation_id = 'gen-a'`, 2},
		{"dead letter", `UPDATE fact_work_items SET status = 'dead_letter', attempt_count = 3
		    WHERE stage = 'projector' AND generation_id = 'gen-a'`, 3},
		{"legacy failed", `UPDATE fact_work_items SET status = 'failed', attempt_count = 3
		    WHERE stage = 'projector' AND generation_id = 'gen-a'`, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := openReprojectProof(t)
			ctx := context.Background()
			p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
			p.project()
			if _, err := p.db.ExecContext(ctx, tc.setup); err != nil {
				t.Fatalf("setup: %v", err)
			}
			p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
			status, reopens, owner, attempts := p.workRowAttempts("gen-a")
			if status != "pending" || reopens != 1 || owner.Valid || attempts != tc.wantAttempts {
				t.Fatalf("gen-a work = %s reopens=%d owner=%v attempts=%d, want pending reopens=1 no owner attempts=%d",
					status, reopens, owner, attempts, tc.wantAttempts)
			}
			state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
			if err != nil || state.ReconcileRequestedAt.IsZero() {
				t.Fatalf("ReconcileRequestedAt = %v (%v), want the re-open stamp", state.ReconcileRequestedAt, err)
			}
		})
	}
}

// TestPendingWithoutLiveWorkStoresLive (ruling a9-126): a pending generation
// whose projector work can no longer run (here dead-lettered while the
// generation stayed pending) is not a duplicate target: the same snapshot is
// stored. FullReconcileState reports the newest full's commit and liveness
// that the sweep holds on.
func TestPendingWithoutLiveWorkStoresLive(t *testing.T) {
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-b", "hint-b", "sha-b", ""))
	p.project()
	p.commit(p.generation("gen-x", "hint-x", "sha-x", ""))
	state, err := p.store.FullReconcileState(ctx, p.scope.ScopeID)
	if err != nil || state.LatestFullSourceCommitSHA != "sha-x" || !state.LatestFullWorkLive {
		t.Fatalf("state = commit %q live %v (%v), want sha-x and live", state.LatestFullSourceCommitSHA, state.LatestFullWorkLive, err)
	}
	if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items SET status = 'dead_letter'
WHERE stage = 'projector' AND generation_id = 'gen-x'`); err != nil {
		t.Fatalf("dead-letter gen-x work: %v", err)
	}
	if state, err = p.store.FullReconcileState(ctx, p.scope.ScopeID); err != nil || state.LatestFullWorkLive {
		t.Fatalf("state live = %v (%v), want not live", state.LatestFullWorkLive, err)
	}
	before := p.rowCounts()
	p.commit(p.generation("gen-x-again", "hint-x", "sha-x", "in_flight_expired"))
	if after := p.rowCounts(); after["scope_generations"] != before["scope_generations"]+1 || after["fact_records"] != before["fact_records"]+p.facts {
		t.Fatalf("rows %v -> %v against a pending match without live work, want one stored generation", before, after)
	}
}
