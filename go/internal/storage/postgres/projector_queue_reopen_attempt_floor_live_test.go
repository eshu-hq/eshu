// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11185 disposable PostgreSQL 18 proof that the reconcile re-open and the refinalize re-enqueue never lower a projector row's attempt_count: a finished row keeps its count with the replay baseline set to it and both refund counters at 0, an expired lease keeps every counter, a live or pending row is not re-opened, and the re-opened row gets exactly a new row's retry budget and first backoff; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// This file holds the producer and consumer proofs of #11185 part A: a
// re-open never lowers attempt_count, the claim fence. A reopened row instead
// gets a new row's retry allowance through replay_attempt_baseline, as the
// operator replays do (#11182).

// reopenRowState is one projector work row's attempt fence and budget
// counters.
type reopenRowState struct {
	status                          string
	attempt, baseline, waits, paced int
}

// seedWorkRow inserts one projector work row with the given attempt fence and
// counters. A non-zero claimUntil sets a lease owned by "other-worker".
func (f *staleFenceFixture) seedWorkRow(workItemID, scopeID, generationID, status string, state reopenRowState, claimUntil time.Time) {
	f.t.Helper()
	var owner, until any
	if !claimUntil.IsZero() {
		owner, until = "other-worker", claimUntil
	}
	if _, err := f.db.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    admission_wait_attempts, source_paced_waits, replay_attempt_baseline,
    lease_owner, claim_until, visible_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, $5, $6, $7, $8, $9, $10, now() - interval '1 minute',
          '{}'::jsonb, now() - interval '1 minute', now() - interval '1 minute')`,
		workItemID, scopeID, generationID, status, state.attempt, state.waits, state.paced, state.baseline,
		owner, until); err != nil {
		f.t.Fatalf("seed work row %s: %v", workItemID, err)
	}
}

// readRowState reads one work row's attempt fence and counters.
func (f *staleFenceFixture) readRowState(workItemID string) reopenRowState {
	f.t.Helper()
	var state reopenRowState
	if err := f.db.QueryRow(`
SELECT status, attempt_count, replay_attempt_baseline, admission_wait_attempts, source_paced_waits
FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(
		&state.status, &state.attempt, &state.baseline, &state.waits, &state.paced); err != nil {
		f.t.Fatalf("read %s: %v", workItemID, err)
	}
	return state
}

// TestReprojectReopenKeepsAttemptFenceLive is the producer proof for the three
// re-open writers that share reprojectReopenedCTE. A row whose run ended
// (succeeded, failed, dead_letter) keeps attempt_count, raised to at least 1,
// gets that value as its replay baseline and both refund counters back to 0.
// An expired lease keeps every counter, as before. A live lease, pending or
// retrying row is not re-opened at all.
func TestReprojectReopenKeepsAttemptFenceLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	seeded := reopenRowState{attempt: 4, baseline: 1, waits: 1, paced: 1}
	cases := []struct {
		name      string
		status    string
		seed      reopenRowState
		claimLive time.Duration // zero: no lease; >0 live; <0 expired
		reason    string
		want      reopenRowState
	}{
		{"succeeded", "succeeded", seeded, 0, telemetry.RefreshSkipReasonReconcileReprojected, reopenRowState{"pending", 4, 4, 0, 0}},
		{"failed", "failed", seeded, 0, telemetry.RefreshSkipReasonReconcileReprojected, reopenRowState{"pending", 4, 4, 0, 0}},
		{"dead_letter", "dead_letter", seeded, 0, telemetry.RefreshSkipReasonReconcileReprojected, reopenRowState{"pending", 4, 4, 0, 0}},
		{"dead_letter_at_zero", "dead_letter", reopenRowState{}, 0, telemetry.RefreshSkipReasonReconcileReprojected, reopenRowState{"pending", 1, 1, 0, 0}},
		{"expired_lease", "running", seeded, -time.Minute, telemetry.RefreshSkipReasonReconcileReprojected, reopenRowState{"pending", 4, 1, 1, 1}},
		{"live_lease", "running", seeded, time.Hour, telemetry.RefreshSkipReasonReconcileReprojectionPending, reopenRowState{"running", 4, 1, 1, 1}},
		{"pending", "pending", seeded, 0, telemetry.RefreshSkipReasonReconcileReprojectionPending, reopenRowState{"pending", 4, 1, 1, 1}},
		{"retrying", "retrying", seeded, 0, telemetry.RefreshSkipReasonReconcileReprojectionPending, reopenRowState{"retrying", 4, 1, 1, 1}},
	}
	for _, variant := range staleFenceReopenVariants {
		for _, tc := range cases {
			scopeID := fmt.Sprintf("a-%s-%s-%d", variant.name, tc.name, time.Now().UnixNano())
			generationID := scopeID + "-g"
			f.seedGeneration(scopeID, generationID, "active", variant.seedIdentity)
			var until time.Time
			if tc.claimLive != 0 {
				until = time.Now().UTC().Add(tc.claimLive)
			}
			workItemID := projectorWorkItemID(scopeID, generationID)
			f.seedWorkRow(workItemID, scopeID, generationID, tc.status, tc.seed, until)
			if reason := variant.reopen(f, scopeID, generationID); reason != tc.reason {
				t.Errorf("%s/%s: reason = %q, want %q", variant.name, tc.name, reason, tc.reason)
			}
			if got := f.readRowState(workItemID); got != tc.want {
				t.Errorf("%s/%s: row = %+v, want %+v", variant.name, tc.name, got, tc.want)
			}
		}
	}
}

// TestRefinalizeRerunKeepsAttemptFenceLive is the producer proof for the
// refinalize re-enqueue: it keeps attempt_count on every existing row, sets
// the replay baseline to it and resets both refund counters, and a new row
// starts at 0 with baseline 0.
func TestRefinalizeRerunKeepsAttemptFenceLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	for _, tc := range []struct {
		name   string
		status string
		live   bool
	}{{"succeeded", "succeeded", false}, {"dead_letter", "dead_letter", false}, {"live_lease", "claimed", true}} {
		scopeID := fmt.Sprintf("r-%s-%d", tc.name, time.Now().UnixNano())
		generationID := scopeID + "-g"
		f.seedGeneration(scopeID, generationID, "active", "")
		var until time.Time
		if tc.live {
			until = time.Now().UTC().Add(time.Hour)
		}
		workItemID := "refinalize_" + scopeID + "_" + generationID
		f.seedWorkRow(workItemID, scopeID, generationID, tc.status, reopenRowState{attempt: 4, baseline: 1, waits: 2, paced: 1}, until)
		f.refinalize(scopeID, generationID)
		if got, want := f.readRowState(workItemID), (reopenRowState{"pending", 4, 4, 0, 0}); got != want {
			t.Errorf("%s: row = %+v, want %+v", tc.name, got, want)
		}
	}
	scopeID := fmt.Sprintf("r-new-%d", time.Now().UnixNano())
	f.seedGeneration(scopeID, scopeID+"-g", "active", "")
	f.refinalize(scopeID, scopeID+"-g")
	if got, want := f.readRowState("refinalize_"+scopeID+"_"+scopeID+"-g"), (reopenRowState{"pending", 0, 0, 0, 0}); got != want {
		t.Errorf("new row = %+v, want %+v", got, want)
	}
}

// TestReopenedProjectorRowGetsNewRowRetryBudgetLive is the consumer proof: a
// row re-opened at attempt 5 gets exactly MaxAttempts projection claims, and
// its first failure backs off as a new row's first failure does, not as
// attempt 6 of the claim fence would.
func TestReopenedProjectorRowGetsNewRowRetryBudgetLive(t *testing.T) {
	f := newStaleFenceFixture(t)
	reopeners := map[string]func(scopeID, generationID string) string{
		"by_identity": func(scopeID, generationID string) string {
			staleFenceReopenVariants[1].reopen(f, scopeID, generationID)
			return projectorWorkItemID(scopeID, generationID)
		},
		"refinalize": func(scopeID, generationID string) string {
			f.refinalize(scopeID, generationID)
			return "refinalize_" + scopeID + "_" + generationID
		},
	}
	firstFailureDelay := queuestore.ComputeRetryDelay(f.queue.retryDelay(), f.queue.retryMaxDelay(), 0, 1, nil)
	for name, reopen := range reopeners {
		scopeID := fmt.Sprintf("c-%s-%d", name, time.Now().UnixNano())
		generationID := scopeID + "-g"
		f.seedGeneration(scopeID, generationID, "active", "id1")
		f.seedWorkRow(projectorWorkItemID(scopeID, generationID), scopeID, generationID, "succeeded",
			reopenRowState{attempt: 5}, time.Time{})
		if name == "refinalize" {
			f.seedWorkRow("refinalize_"+scopeID+"_"+generationID, scopeID, generationID, "succeeded",
				reopenRowState{attempt: 5}, time.Time{})
		}
		workItemID := reopen(scopeID, generationID)
		// Postgres keeps microseconds; a whole-microsecond clock makes the
		// stored next_attempt_at exact.
		f.clock = time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
		for claim := 1; claim <= f.queue.MaxAttempts; claim++ {
			work := f.claim(fmt.Sprintf("%s claim %d", name, claim))
			if work.AttemptCount != 5+claim || work.ReplayAttemptBaseline != 5 {
				t.Fatalf("%s claim %d = attempt %d baseline %d, want %d and 5", name, claim,
					work.AttemptCount, work.ReplayAttemptBaseline, 5+claim)
			}
			if err := f.queue.Fail(context.Background(), work, staleFenceRetryableError{}); err != nil {
				t.Fatalf("%s claim %d: fail = %v", name, claim, err)
			}
			state := f.readRowState(workItemID)
			want := map[bool]string{true: "dead_letter", false: "retrying"}[claim == f.queue.MaxAttempts]
			if state.status != want {
				t.Fatalf("%s after claim %d: row = %s, want %s (exactly MaxAttempts claims)", name, claim, state.status, want)
			}
			if claim == 1 {
				var next sql.NullTime
				if err := f.db.QueryRow(`SELECT next_attempt_at FROM fact_work_items WHERE work_item_id = $1`,
					workItemID).Scan(&next); err != nil {
					t.Fatalf("read next_attempt_at: %v", err)
				}
				if got := next.Time.Sub(f.clock); got != firstFailureDelay {
					t.Fatalf("%s first failure backs off %v, want the new-row delay %v", name, got, firstFailureDelay)
				}
			}
			f.clock = f.clock.Add(2 * time.Hour)
		}
	}
}
