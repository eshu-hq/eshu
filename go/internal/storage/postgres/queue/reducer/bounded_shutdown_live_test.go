// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11109 disposable PostgreSQL 18 proof, on the production bootstrap schema, that bounded shutdown releases freeze attempt_count across 20 consecutive releases while the failure_details marker counts them and the retry delay escalates to the max; release 21 flips to the counting original class, resumes the attempt budget from the frozen count, and dead-letters under the original class; unbounded releases keep spending budget and dead-lettering as before; and the triage coexists with replay baselines, cross-scope replay flags, and fanout_origin strips
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

// boundedShutdownLiveQueue builds a reducer queue on the proof database with
// an injected clock (advanced past each retry horizon, so no cycle sleeps),
// deterministic backoff (no jitter), and a small max delay so the escalation
// reaches its cap inside the proof.
func boundedShutdownLiveQueue(db *sql.DB, clock *time.Time) reducerqueue.ReducerQueue {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "bounded-shutdown-proof", time.Minute)
	queue.RetryDelay = 2 * time.Second
	queue.MaxRetryDelay = time.Minute
	queue.MaxAttempts = 3
	queue.ClaimDomains = []reducercontract.Domain{reducer.DomainWorkloadMaterialization}
	queue.Now = func() time.Time { return *clock }
	return queue
}

// boundedShutdownSeedItem seeds one pending workload row on a fresh scope and
// returns its id.
func boundedShutdownSeedItem(t *testing.T, ctx context.Context, db *sql.DB, scope string, now time.Time) string {
	t.Helper()
	gen := flaggedFailSeedScope(t, ctx, db, scope, now)
	return flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainWorkloadMaterialization), now)
}

// boundedShutdownClaim claims the proof row, advancing the test when the row
// is not yet due is a failure: the caller must move the clock first.
func boundedShutdownClaim(t *testing.T, ctx context.Context, queue reducerqueue.ReducerQueue, id string) reducercontract.Intent {
	t.Helper()
	intent, claimed, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if !claimed {
		t.Fatalf("Claim() claimed = false, want %s (clock past its horizon?)", id)
	}
	if intent.IntentID != id {
		t.Fatalf("Claim() id = %q, want %q", intent.IntentID, id)
	}
	return intent
}

// boundedShutdownDetails reads one row's failure_details.
func boundedShutdownDetails(t *testing.T, ctx context.Context, db *sql.DB, id string) string {
	t.Helper()
	var details sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT failure_details FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&details); err != nil {
		t.Fatalf("read details %s: %v", id, err)
	}
	return details.String
}

// boundedShutdownWaitRows counts parked wait rows for one work item: the
// bounded class is not-a-wait, so this must stay zero.
func boundedShutdownWaitRows(t *testing.T, ctx context.Context, db *sql.DB, id string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM reducer_waiting_items WHERE work_item_id = $1`, id).Scan(&n); err != nil {
		t.Fatalf("count wait rows %s: %v", id, err)
	}
	return n
}

// TestBoundedShutdownReleaseFreezesBudgetLive is the #11109 live proof that
// 20 consecutive bounded shutdown releases freeze attempt_count at 1, stamp
// releases=1..20 in failure_details, escalate the retry delay to the max,
// never park a wait row, and restart the marker after an intervening
// non-shutdown failure.
func TestBoundedShutdownReleaseFreezesBudgetLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := boundedShutdownSeedItem(t, ctx, db, "bounded-freeze", now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)

	var prevDelay time.Duration
	for release := 1; release <= 20; release++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if intent.AttemptCount != 1 {
			t.Fatalf("release %d: AttemptCount = %d, want 1 frozen", release, intent.AttemptCount)
		}
		if release == 1 {
			if intent.Failure != nil {
				t.Fatalf("release 1: Failure = %+v, want nil (no prior verdict)", intent.Failure)
			}
		} else {
			if intent.Failure == nil || intent.Failure.FailureClass != boundedShutdownTestBoundedClass {
				t.Fatalf("release %d: Failure = %+v, want the bounded prior", release, intent.Failure)
			}
			if want := "bounded-shutdown-release: releases=" + strconv.Itoa(release-1) + " "; !strings.Contains(intent.Failure.Details, want) {
				t.Fatalf("release %d: prior details = %q, want marker %q", release, intent.Failure.Details, want)
			}
		}
		failTime := clock
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
			t.Fatalf("release %d: Fail() error = %v", release, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		if row.status != "retrying" {
			t.Fatalf("release %d: status = %q, want retrying", release, row.status)
		}
		if row.failureClass != boundedShutdownTestBoundedClass {
			t.Fatalf("release %d: failure_class = %q, want bounded", release, row.failureClass)
		}
		if row.attempts != 1 {
			t.Fatalf("release %d: attempt_count = %d, want 1 frozen", release, row.attempts)
		}
		details := boundedShutdownDetails(t, ctx, db, id)
		if want := "bounded-shutdown-release: releases=" + strconv.Itoa(release) + " cycle-started-at="; !strings.Contains(details, want) {
			t.Fatalf("release %d: details = %q, want marker %q", release, details, want)
		}
		if !row.nextAttempt.Valid {
			t.Fatalf("release %d: next_attempt_at is NULL, want the retry horizon", release)
		}
		delay := row.nextAttempt.Time.Sub(failTime)
		wantDelay := queuestore.ComputeRetryDelay(2*time.Second, time.Minute, 0, max(1, release), nil)
		if delay != wantDelay {
			t.Fatalf("release %d: delay = %v, want %v", release, delay, wantDelay)
		}
		if release > 1 && delay < prevDelay {
			t.Fatalf("release %d: delay = %v, want >= prior %v (escalating)", release, delay, prevDelay)
		}
		prevDelay = delay
		if n := boundedShutdownWaitRows(t, ctx, db, id); n != 0 {
			t.Fatalf("release %d: parked %d wait rows, want 0 (not-a-wait)", release, n)
		}
		clock = row.nextAttempt.Time.Add(time.Second)
	}
	if prevDelay != time.Minute {
		t.Fatalf("release 20 delay = %v, want the %v cap", prevDelay, time.Minute)
	}

	// An intervening non-shutdown failure breaks consecutiveness: it retries
	// counting, the next claim spends an attempt, and the following bounded
	// release restarts at releases=1.
	intent := boundedShutdownClaim(t, ctx, queue, id)
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: "proof_counting_transient"}); err != nil {
		t.Fatalf("intervening Fail() error = %v", err)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" || row.failureClass != "proof_counting_transient" {
		t.Fatalf("intervening row = (%q, %q), want (retrying, proof_counting_transient)", row.status, row.failureClass)
	}
	clock = row.nextAttempt.Time.Add(time.Second)
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 2 {
		t.Fatalf("post-intervening AttemptCount = %d, want 2 (counting spent one)", intent.AttemptCount)
	}
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("post-intervening Fail() error = %v", err)
	}
	row = readFlaggedFailRow(t, ctx, db, id)
	if row.failureClass != boundedShutdownTestBoundedClass {
		t.Fatalf("post-intervening class = %q, want bounded", row.failureClass)
	}
	if details := boundedShutdownDetails(t, ctx, db, id); !strings.Contains(details, "bounded-shutdown-release: releases=1 cycle-started-at=") {
		t.Fatalf("post-intervening details = %q, want a restarted releases=1 marker", details)
	}
	clock = row.nextAttempt.Time.Add(time.Second)
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 2 {
		t.Fatalf("restarted run AttemptCount = %d, want 2 frozen", intent.AttemptCount)
	}
}

// TestBoundedShutdownReleaseCapFlipsLive proves release 21 flips to the
// original counting class, the budget resumes from the frozen count, and the
// row dead-letters under the original class — never bounded.
func TestBoundedShutdownReleaseCapFlipsLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := boundedShutdownSeedItem(t, ctx, db, "bounded-flip", now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)

	for release := 1; release <= 20; release++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
			t.Fatalf("release %d: Fail() error = %v", release, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		if row.status != "retrying" || row.failureClass != boundedShutdownTestBoundedClass || row.attempts != 1 {
			t.Fatalf("release %d: row = (%q, %q, %d), want (retrying, bounded, 1)", release, row.status, row.failureClass, row.attempts)
		}
		clock = row.nextAttempt.Time.Add(time.Second)
	}

	// Release 21 flips to counting with budget remaining (frozen 1 of 3).
	intent := boundedShutdownClaim(t, ctx, queue, id)
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("release 21: Fail() error = %v", err)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" || row.failureClass != boundedShutdownTestOriginalClass {
		t.Fatalf("release 21: row = (%q, %q), want (retrying, original)", row.status, row.failureClass)
	}
	if details := boundedShutdownDetails(t, ctx, db, id); !strings.Contains(details, "bounded-shutdown-release: releases=21 cycle-started-at=") {
		t.Fatalf("release 21: details = %q, want the cap marker releases=21", details)
	}
	clock = row.nextAttempt.Time.Add(time.Second)

	// The sticky cap keeps flipping: attempt 2 retries counting...
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 2 {
		t.Fatalf("post-flip AttemptCount = %d, want 2 (counting resumed)", intent.AttemptCount)
	}
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("post-flip Fail() error = %v", err)
	}
	row = readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" || row.failureClass != boundedShutdownTestOriginalClass {
		t.Fatalf("post-flip row = (%q, %q), want (retrying, original)", row.status, row.failureClass)
	}
	clock = row.nextAttempt.Time.Add(time.Second)

	// ...and the spent budget dead-letters under the original class.
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 3 {
		t.Fatalf("final AttemptCount = %d, want 3", intent.AttemptCount)
	}
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("final Fail() error = %v", err)
	}
	row = readFlaggedFailRow(t, ctx, db, id)
	if row.status != "dead_letter" {
		t.Fatalf("final status = %q, want dead_letter", row.status)
	}
	if row.failureClass != boundedShutdownTestOriginalClass {
		t.Fatalf("final failure_class = %q, want the original (never bounded)", row.failureClass)
	}
	if row.attempts != 3 {
		t.Fatalf("final attempt_count = %d, want 3", row.attempts)
	}
	if details := boundedShutdownDetails(t, ctx, db, id); strings.Contains(details, "bounded-shutdown-release:") {
		t.Fatalf("final details = %q, want no run marker on a terminal row", details)
	}
}

// TestUnboundedShutdownReleaseStillCountsLive is the unbounded regression:
// the original class spends the attempt budget and dead-letters exactly as
// before, stamping no marker.
func TestUnboundedShutdownReleaseStillCountsLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := boundedShutdownSeedItem(t, ctx, db, "unbounded-counts", now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)

	for attempt := 1; attempt <= 3; attempt++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if intent.AttemptCount != attempt {
			t.Fatalf("attempt %d: AttemptCount = %d", attempt, intent.AttemptCount)
		}
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestOriginalClass}); err != nil {
			t.Fatalf("attempt %d: Fail() error = %v", attempt, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		if details := boundedShutdownDetails(t, ctx, db, id); strings.Contains(details, "bounded-shutdown-release:") {
			t.Fatalf("attempt %d: details = %q, want no run marker", attempt, details)
		}
		if attempt < 3 {
			if row.status != "retrying" || row.failureClass != boundedShutdownTestOriginalClass {
				t.Fatalf("attempt %d: row = (%q, %q), want (retrying, original)", attempt, row.status, row.failureClass)
			}
			clock = row.nextAttempt.Time.Add(time.Second)
		} else {
			if row.status != "dead_letter" || row.failureClass != boundedShutdownTestOriginalClass {
				t.Fatalf("attempt %d: row = (%q, %q), want (dead_letter, original)", attempt, row.status, row.failureClass)
			}
		}
	}
}

// TestBoundedShutdownReleaseCoexistsWithReplayLive proves clean coexistence
// with the #11184 replay baseline: a replayed dead letter restarts its
// bounded run at releases=1 with a fresh backoff while the attempt fence
// stays monotonic.
func TestBoundedShutdownReleaseCoexistsWithReplayLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	const scope = "bounded-replay"
	id := boundedShutdownSeedItem(t, ctx, db, scope, now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)

	// Spend the budget with counting failures so the row dead-letters.
	for attempt := 1; attempt <= 3; attempt++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: "proof_counting_transient"}); err != nil {
			t.Fatalf("spend %d: Fail() error = %v", attempt, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		if attempt < 3 {
			clock = row.nextAttempt.Time.Add(time.Second)
		} else if row.status != "dead_letter" {
			t.Fatalf("spend %d: status = %q, want dead_letter", attempt, row.status)
		}
	}

	recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: db})
	result, err := recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{Stage: recovery.StageReducer, ScopeIDs: []string{scope}}, clock)
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v", err)
	}
	if len(result.WorkItemIDs) != 1 || result.WorkItemIDs[0] != id {
		t.Fatalf("ReplayFailedWorkItems() ids = %v, want [%s]", result.WorkItemIDs, id)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "pending" || row.attempts != 3 || row.baseline != 3 {
		t.Fatalf("replayed row = (%q, %d, baseline %d), want (pending, 3, 3)", row.status, row.attempts, row.baseline)
	}
	if row.failureClass != "" {
		t.Fatalf("replayed failure_class = %q, want cleared", row.failureClass)
	}

	intent := boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 4 {
		t.Fatalf("post-replay AttemptCount = %d, want 4 (monotonic fence)", intent.AttemptCount)
	}
	if intent.Failure != nil {
		t.Fatalf("post-replay Failure = %+v, want nil (replay cleared it)", intent.Failure)
	}
	failTime := clock
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("post-replay Fail() error = %v", err)
	}
	row = readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" || row.failureClass != boundedShutdownTestBoundedClass || row.attempts != 4 {
		t.Fatalf("post-replay row = (%q, %q, %d), want (retrying, bounded, 4 frozen)", row.status, row.failureClass, row.attempts)
	}
	details := boundedShutdownDetails(t, ctx, db, id)
	if !strings.Contains(details, "bounded-shutdown-release: releases=1 cycle-started-at=") {
		t.Fatalf("post-replay details = %q, want a fresh releases=1 marker", details)
	}
	// Fresh backoff: effective attempts (4-3=1), not the fence (4).
	wantDelay := queuestore.ComputeRetryDelay(2*time.Second, time.Minute, 0, 1, nil)
	if got := row.nextAttempt.Time.Sub(failTime); got != wantDelay {
		t.Fatalf("post-replay delay = %v, want fresh %v", got, wantDelay)
	}
}

// TestBoundedShutdownReleaseCoexistsWithFlaggedReplayLive proves clean
// coexistence with the #11159 flag and the #11173 stamp strip: a flagged
// bounded retry consumes the flag, strips fanout_origin, and continues the
// run; a flagged release-21 flip safely reopens instead of dead-lettering.
func TestBoundedShutdownReleaseCoexistsWithFlaggedReplayLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := boundedShutdownSeedItem(t, ctx, db, "bounded-flagged", now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)

	// Drive a bounded run to releases=3.
	for release := 1; release <= 3; release++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
			t.Fatalf("release %d: Fail() error = %v", release, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		clock = row.nextAttempt.Time.Add(time.Second)
	}
	intent := boundedShutdownClaim(t, ctx, queue, id)
	flagProofItem(t, ctx, db, id, `{"scope":"bounded-flagged","generation":"gen"}`)
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET payload = payload || '{"fanout_owed": true}'::jsonb WHERE work_item_id = $1`, id); err != nil {
		t.Fatalf("seed fanout_owed: %v", err)
	}
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("flagged Fail() error = %v", err)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" || row.failureClass != boundedShutdownTestBoundedClass {
		t.Fatalf("flagged row = (%q, %q), want (retrying, bounded)", row.status, row.failureClass)
	}
	if row.flag {
		t.Fatal("flagged row still flagged, want the retry to consume it")
	}
	if row.hasStamp {
		t.Fatal("flagged row still stamped, want fanout_origin stripped")
	}
	if !row.owed {
		t.Fatal("flagged row lost fanout_owed, want it preserved")
	}
	if details := boundedShutdownDetails(t, ctx, db, id); !strings.Contains(details, "bounded-shutdown-release: releases=4 cycle-started-at=") {
		t.Fatalf("flagged details = %q, want the continued releases=4 marker", details)
	}
	clock = row.nextAttempt.Time.Add(time.Second)

	// Drive the same run to releases=20, flag it, and take release 21: the
	// flip has budget remaining (1 of 3), so it retries counting — and the
	// retry consumes the flag and strips the stamp.
	for release := 5; release <= 20; release++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
			t.Fatalf("release %d: Fail() error = %v", release, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		clock = row.nextAttempt.Time.Add(time.Second)
	}
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 1 {
		t.Fatalf("pre-flip AttemptCount = %d, want 1 frozen", intent.AttemptCount)
	}
	flagProofItem(t, ctx, db, id, `{"scope":"bounded-flagged","generation":"gen"}`)
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("flagged flip Fail() error = %v", err)
	}
	row = readFlaggedFailRow(t, ctx, db, id)
	// The flip resolves to counting with budget remaining (1 of 3), so this
	// release retries counting — and the retry consumes the flag and strip.
	if row.status != "retrying" || row.failureClass != boundedShutdownTestOriginalClass {
		t.Fatalf("flagged flip row = (%q, %q), want (retrying, original)", row.status, row.failureClass)
	}
	if row.flag {
		t.Fatal("flagged flip still flagged, want the retry to consume it")
	}
	if row.hasStamp {
		t.Fatal("flagged flip still stamped, want fanout_origin stripped")
	}
}

// TestBoundedShutdownFlaggedTerminalFlipReopensLive proves the flip composes
// with the #11159 safe-reopen arm: a flagged release-21 flip with no budget
// left reopens to pending (attempts and baseline zeroed, flag consumed,
// failure cleared, stamp stripped) instead of dead-lettering.
func TestBoundedShutdownFlaggedTerminalFlipReopensLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := boundedShutdownSeedItem(t, ctx, db, "bounded-terminal-flip", now)
	clock := now
	queue := boundedShutdownLiveQueue(db, &clock)
	queue.MaxAttempts = 1

	for release := 1; release <= 20; release++ {
		intent := boundedShutdownClaim(t, ctx, queue, id)
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
			t.Fatalf("release %d: Fail() error = %v", release, err)
		}
		row := readFlaggedFailRow(t, ctx, db, id)
		if row.status != "retrying" {
			t.Fatalf("release %d: status = %q, want retrying (non-counting ignores the budget of 1)", release, row.status)
		}
		clock = row.nextAttempt.Time.Add(time.Second)
	}
	intent := boundedShutdownClaim(t, ctx, queue, id)
	flagProofItem(t, ctx, db, id, `{"scope":"bounded-terminal-flip","generation":"gen"}`)
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: boundedShutdownTestBoundedClass}); err != nil {
		t.Fatalf("flagged terminal flip Fail() error = %v", err)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "pending" {
		t.Fatalf("flagged terminal flip status = %q, want pending (safe reopen)", row.status)
	}
	if row.attempts != 0 || row.baseline != 0 {
		t.Fatalf("flagged terminal flip = (%d, baseline %d), want (0, 0)", row.attempts, row.baseline)
	}
	if row.flag {
		t.Fatal("flagged terminal flip still flagged, want consumed")
	}
	if row.failureClass != "" {
		t.Fatalf("flagged terminal flip failure_class = %q, want cleared", row.failureClass)
	}
	if row.hasStamp {
		t.Fatal("flagged terminal flip still stamped, want fanout_origin stripped")
	}
	if row.reason != "cross_scope_replay" {
		t.Fatalf("flagged terminal flip reason = %q, want cross_scope_replay", row.reason)
	}
	// The reopened row starts a genuinely fresh run.
	clock = clock.Add(time.Second)
	intent = boundedShutdownClaim(t, ctx, queue, id)
	if intent.AttemptCount != 1 || intent.Failure != nil {
		t.Fatalf("reopened claim = (%d, %+v), want (1, nil)", intent.AttemptCount, intent.Failure)
	}
}
