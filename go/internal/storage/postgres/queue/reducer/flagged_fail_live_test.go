// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11159 disposable PostgreSQL 18 proof, on the production bootstrap schema, that a flagged reducer row failing terminally reopens immediately for safe classes (pending, zeroed attempts and baseline, consumed flag, cross_scope_replay reason, stripped stamp, requeue counted, no dead letter) and dead-letters with the flag preserved for unsafe classes (dead_letter, kept failure evidence, stripped stamp, dead letter counted, WARN logged); covers supply_chain_impact, container_image_identity and workload_materialization, order independence, a concurrent fan-out race, and replay consumption; local run about 60s on postgres:18, timings logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/poison"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// flaggedFailStamp is the one-hop stamp a fan-out wrote before the proof
// flags the row; both fail arms must strip it.
const flaggedFailStamp = `{"scope_id":"scope:origin","generation_id":"g-origin","intent_id":"i-origin","cve_ids":["CVE-2026-0001"]}`

// TestFlaggedFailSafeClassReopensLive proves the #11159 safe arm end to end:
// claim, flag with a stamp, then a terminal fail in a safe class reopens the
// row to pending at fail time with the full reopen reset. It runs the same
// flow on supply_chain_impact, container_image_identity (the twin SQL,
// including the v2/v3 pending arming), and workload_materialization.
func TestFlaggedFailSafeClassReopensLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	inst, reader := newDeadLetterInstruments(t)

	domains := []struct {
		name   string
		domain reducercontract.Domain
	}{
		{"supply_chain_impact", reducer.DomainSupplyChainImpact},
		{"container_image_identity", reducer.DomainContainerImageIdentity},
		{"workload_materialization", reducer.DomainWorkloadMaterialization},
	}
	var reopened int64
	for _, tc := range domains {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			queue := flaggedFailProofQueue(db, tc.domain, inst, &logs)
			scope := "flagged-safe-" + tc.name
			now := time.Now().UTC().Truncate(time.Microsecond)
			gen := flaggedFailSeedScope(t, ctx, db, scope, now)
			id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(tc.domain), now)
			if tc.domain == reducer.DomainContainerImageIdentity {
				// The v2/v3 status check requires status = authorized
				// status while required, so arm both sides together.
				if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET container_image_identity_v2_required = TRUE, container_image_identity_v3_required = TRUE,
    container_image_identity_v2_authorized_status = 'pending', container_image_identity_v3_authorized_status = 'pending'
WHERE work_item_id = $1`, id); err != nil {
					t.Fatalf("arm identity requirements: %v", err)
				}
			}

			intent, claimed, err := queue.Claim(ctx)
			if err != nil {
				t.Fatalf("Claim() error = %v", err)
			}
			if !claimed {
				t.Fatalf("Claim() claimed = false, want the pending %s row", tc.name)
			}
			flagProofItem(t, ctx, db, id, flaggedFailStamp)

			safe := string(failure.TriageClassRetryExhausted)
			if err := queue.Fail(ctx, intent, flaggedFailClassError{class: safe}); err != nil {
				t.Fatalf("Fail() error = %v", err)
			}

			row := readFlaggedFailRow(t, ctx, db, id)
			if row.status != "pending" {
				t.Fatalf("status = %q, want pending", row.status)
			}
			if row.attempts != 0 || row.baseline != 0 {
				t.Fatalf("attempts = %d baseline = %d, want 0/0", row.attempts, row.baseline)
			}
			if row.flag {
				t.Fatal("cross_scope_replay_required = true, want the flag consumed")
			}
			if row.reason != string(telemetry.RequeueReasonCrossScopeReplay) {
				t.Fatalf("last_requeue_reason = %q, want cross_scope_replay", row.reason)
			}
			if row.failureClass != "" {
				t.Fatalf("failure_class = %q, want cleared", row.failureClass)
			}
			if row.leaseOwner.Valid || row.claimUntil.Valid {
				t.Fatalf("lease = %+v/%+v, want cleared", row.leaseOwner, row.claimUntil)
			}
			if !row.visibleAt.Valid {
				t.Fatal("visible_at is NULL, want advanced to the fail")
			}
			if row.nextAttempt.Valid {
				t.Fatalf("next_attempt_at = %v, want NULL", row.nextAttempt.Time)
			}
			if !row.reopenedAt.Valid {
				t.Fatal("reopened_at is NULL, want stamped")
			}
			if row.hasStamp {
				t.Fatal("fanout_origin still present, want stripped")
			}
			if tc.domain == reducer.DomainContainerImageIdentity && (row.v2 != "pending" || row.v3 != "pending") {
				t.Fatalf("v2/v3 authorized = %q/%q, want pending/pending", row.v2, row.v3)
			}
			for _, want := range []string{`"work_item_id":"` + id + `"`, `"domain":"` + tc.name + `"`, `"failure_class":"` + safe + `"`, `"requeue_reason":"cross_scope_replay"`} {
				if !strings.Contains(logs.String(), want) {
					t.Fatalf("INFO log lacks %s:\n%s", want, logs.String())
				}
			}
			reopened++
		})
	}

	requirePoints(t, deadLetterPoints(t, reader), map[string]int64{})
	requireRequeuePoints(t, requeuePoints(t, reader), map[string]int64{string(telemetry.RequeueReasonCrossScopeReplay): reopened})
}

// TestFlaggedFailUnsafeClassPreservesLive proves the #11159 unsafe arm:
// claim, flag with a stamp, then a terminal fail in an unsafe class lands in
// dead_letter with the flag preserved, the failure evidence kept, and the
// stamp stripped.
func TestFlaggedFailUnsafeClassPreservesLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	inst, reader := newDeadLetterInstruments(t)

	deadLettered := map[string]int64{}
	for _, unsafe := range []string{string(failure.TriageClassProjectionBug), string(failure.TriageClassInputInvalid)} {
		t.Run(unsafe, func(t *testing.T) {
			var logs bytes.Buffer
			queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, inst, &logs)
			safe := strings.ReplaceAll(unsafe, "_", "-")
			scope := "flagged-unsafe-" + safe
			now := time.Now().UTC().Truncate(time.Microsecond)
			gen := flaggedFailSeedScope(t, ctx, db, scope, now)
			id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainSupplyChainImpact), now)

			intent, claimed, err := queue.Claim(ctx)
			if err != nil {
				t.Fatalf("Claim() error = %v", err)
			}
			if !claimed {
				t.Fatal("Claim() claimed = false, want the pending row")
			}
			flagProofItem(t, ctx, db, id, flaggedFailStamp)

			if err := queue.Fail(ctx, intent, flaggedFailClassError{class: unsafe}); err != nil {
				t.Fatalf("Fail() error = %v", err)
			}

			row := readFlaggedFailRow(t, ctx, db, id)
			if row.status != "dead_letter" {
				t.Fatalf("status = %q, want dead_letter", row.status)
			}
			if !row.flag {
				t.Fatal("cross_scope_replay_required = false, want preserved")
			}
			if row.failureClass != unsafe {
				t.Fatalf("failure_class = %q, want %q kept", row.failureClass, unsafe)
			}
			if row.attempts != 1 {
				t.Fatalf("attempt_count = %d, want the kept claim fence 1", row.attempts)
			}
			if row.hasStamp {
				t.Fatal("fanout_origin still present, want stripped at dead-letter time")
			}
			for _, want := range []string{`"work_item_id":"` + id + `"`, `"failure_class":"` + unsafe + `"`, `"cross_scope_replay_preserved":true`} {
				if !strings.Contains(logs.String(), want) {
					t.Fatalf("WARN log lacks %s:\n%s", want, logs.String())
				}
			}
			deadLettered["reducer/"+unsafe]++
		})
	}

	requirePoints(t, deadLetterPoints(t, reader), deadLettered)
	requireRequeuePoints(t, requeuePoints(t, reader), map[string]int64{})
}

// TestFlaggedFailEmptyClassReopensLive proves the SQL-level empty-class arm:
// a flagged row failing with an empty class reopens, so a class-less failure
// still gets its owed rerun. failIntent always binds a triage class, so this
// drives the shipped statement directly.
func TestFlaggedFailEmptyClassReopensLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
	scope := "flagged-empty"
	now := time.Now().UTC().Truncate(time.Microsecond)
	gen := flaggedFailSeedScope(t, ctx, db, scope, now)
	id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainSupplyChainImpact), now)
	intent, claimed, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if !claimed {
		t.Fatal("Claim() claimed = false, want the pending row")
	}
	flagProofItem(t, ctx, db, id, flaggedFailStamp)

	outcome, err := reducerqueue.QueryFailOutcome(ctx, postgres.SQLDB{DB: db}, "flagged empty-class proof", reducerqueue.FailReducerWorkQuery,
		now, "", "empty", "empty", id, queue.LeaseOwner, reducerqueue.ClaimedAtValue(intent), recovery.UnsafeReplayFailureClasses())
	if err != nil {
		t.Fatalf("fail statement error = %v", err)
	}
	if outcome.Matched != 1 || outcome.PostStatus != "pending" || outcome.PostFlag {
		t.Fatalf("outcome = %+v, want {1 pending false}", outcome)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "pending" || row.flag || row.hasStamp {
		t.Fatalf("row = %+v, want reopened without flag or stamp", row)
	}
}

// TestFlaggedFailOrderIndependenceLive proves the safe outcome does not
// depend on whether the flag or the terminal fail lands first: a holder
// flagged 1s before its terminal fail ends in the same reopened state as a
// holder whose fan-out arrives 1s after its terminal fail.
func TestFlaggedFailOrderIndependenceLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	var logs bytes.Buffer
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &logs)
	fanout := supplyfanout.SupplyChainImpactFanOutStore{DB: postgres.SQLDB{DB: db}, LeaseOwner: queue.LeaseOwner}
	safe := string(failure.TriageClassRetryExhausted)

	seed := func(tag string) string {
		scope := "flagged-order-" + tag
		now := time.Now().UTC().Truncate(time.Microsecond)
		gen := flaggedFailSeedScope(t, ctx, db, scope, now)
		id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainSupplyChainImpact), now)
		return id
	}
	claim := func(id string) reducercontract.Intent {
		return claimProofItem(t, ctx, queue, id)
	}

	// Path A: the flag lands 1s before the terminal fail.
	idA := seed("a")
	intentA := claim(idA)
	flagProofItem(t, ctx, db, idA, flaggedFailStamp)
	time.Sleep(time.Second)
	if err := queue.Fail(ctx, intentA, flaggedFailClassError{class: safe}); err != nil {
		t.Fatalf("path A Fail() error = %v", err)
	}
	rowA := readFlaggedFailRow(t, ctx, db, idA)

	// Path B: the terminal fail lands first (unflagged, so it dead-letters),
	// then the fan-out arrives 1s later and reopens the safe dead letter.
	idB := seed("b")
	intentB := claim(idB)
	if err := queue.Fail(ctx, intentB, flaggedFailClassError{class: safe}); err != nil {
		t.Fatalf("path B Fail() error = %v", err)
	}
	if row := readFlaggedFailRow(t, ctx, db, idB); row.status != "dead_letter" || row.flag {
		t.Fatalf("path B mid-state = %+v, want unflagged dead_letter", row)
	}
	time.Sleep(time.Second)
	reopen, err := fanout.ReopenHolderDetailed(ctx, "flagged-order-b", supplychaincore.FanOutOrigin{
		SourceScopeID: "scope:origin-b", SourceGenerationID: "g-origin", SourceIntentID: "i-origin",
	})
	if err != nil {
		t.Fatalf("path B reopen error = %v", err)
	}
	if reopen.Outcome != supplychaincore.FanOutDeadLetterReopened {
		t.Fatalf("path B reopen outcome = %v, want dead_letter_reopened", reopen.Outcome)
	}
	rowB := readFlaggedFailRow(t, ctx, db, idB)

	for tag, row := range map[string]flaggedFailRow{"A": rowA, "B": rowB} {
		if row.status != "pending" || row.attempts != 0 || row.baseline != 0 {
			t.Fatalf("path %s: status/attempts/baseline = %s/%d/%d, want pending/0/0", tag, row.status, row.attempts, row.baseline)
		}
		if row.flag || row.hasStamp || row.failureClass != "" {
			t.Fatalf("path %s: flag/stamp/class = %v/%v/%q, want consumed", tag, row.flag, row.hasStamp, row.failureClass)
		}
	}
	if rowA.reason != string(telemetry.RequeueReasonCrossScopeReplay) {
		t.Fatalf("path A reason = %q, want cross_scope_replay", rowA.reason)
	}
	if rowB.reason != string(telemetry.RequeueReasonFanoutHolder) {
		t.Fatalf("path B reason = %q, want fanout_holder", rowB.reason)
	}
}

// TestFlaggedFailConcurrentFlagRaceLive races a real holder fan-out against
// the fail UPDATE on one claimed row: whichever commits first, the row ends
// pending with its replay debt settled exactly once — never lost, never
// doubled.
func TestFlaggedFailConcurrentFlagRaceLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	safe := string(failure.TriageClassRetryExhausted)

	for round := 0; round < 2; round++ {
		tag := string(rune('a' + round))
		scopeID := "flagged-race-" + tag
		now := time.Now().UTC().Truncate(time.Microsecond)
		gen := flaggedFailSeedScope(t, ctx, db, scopeID, now)
		id := flaggedFailSeedItem(t, ctx, db, scopeID, gen, string(reducer.DomainSupplyChainImpact), now)
		mainQueue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
		intent := claimProofItem(t, ctx, mainQueue, id)

		failDB := openFlaggedFailClaimerDB(t, ctx, db)
		fanoutDB := openFlaggedFailClaimerDB(t, ctx, db)
		failQueue := flaggedFailProofQueue(failDB, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
		fanout := supplyfanout.SupplyChainImpactFanOutStore{DB: postgres.SQLDB{DB: fanoutDB}, LeaseOwner: mainQueue.LeaseOwner}

		release := holdFlaggedFailRow(t, ctx, db, id)
		var wg sync.WaitGroup
		var failErr, reopenErr error
		var reopen supplychaincore.FanOutReopen
		wg.Add(2)
		go func() {
			defer wg.Done()
			failErr = failQueue.Fail(ctx, intent, flaggedFailClassError{class: safe})
		}()
		go func() {
			defer wg.Done()
			reopen, reopenErr = fanout.ReopenHolderDetailed(ctx, scopeID, supplychaincore.FanOutOrigin{
				SourceScopeID: "scope:racer", SourceGenerationID: "g", SourceIntentID: "i",
			})
		}()
		awaitFlaggedFailLockWaiters(t, ctx, db, 2)
		release()
		wg.Wait()
		if failErr != nil {
			t.Fatalf("round %d: Fail() error = %v", round, failErr)
		}
		if reopenErr != nil {
			t.Fatalf("round %d: reopen error = %v", round, reopenErr)
		}

		row := readFlaggedFailRow(t, ctx, db, id)
		if row.status != "pending" {
			t.Fatalf("round %d: status = %q (reopen %v), want pending: debt lost", round, row.status, reopen.Outcome)
		}
		if row.flag {
			t.Fatalf("round %d: flag still set (reopen %v), want consumed", round, reopen.Outcome)
		}
		if row.attempts != 0 || row.baseline != 0 {
			t.Fatalf("round %d: attempts/baseline = %d/%d, want 0/0", round, row.attempts, row.baseline)
		}
		if row.reason != string(telemetry.RequeueReasonCrossScopeReplay) && row.reason != string(telemetry.RequeueReasonFanoutHolder) {
			t.Fatalf("round %d: reason = %q, want the winner's reason", round, row.reason)
		}
	}
}

// TestFlaggedDeadLetterReplayConsumesFlagLive proves every replay writer that
// can move a flagged dead_letter back to pending consumes the flag, since
// that run IS the owed rerun: the recovery replay and its bounded drain, the
// retouch, and the holder fan-out reopen. The admin replay arm lives in
// TestAdminReplayConsumesCrossScopeFlagLive (mutation package: the admin
// store would import-cycle this one). The poison sweep rides the same shared
// fragment; it excludes unsafe classes, so its arm runs on a crafted flagged
// safe row.
func TestFlaggedDeadLetterReplayConsumesFlagLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	unsafe := string(failure.TriageClassProjectionBug)
	safe := string(failure.TriageClassRetryExhausted)

	// failFlagged produces a dead_letter through the real fail path, flagged
	// first when flag is set. A flagged safe fail reopens at once, so the
	// fan-out and sweep arms fail unflagged and take the flag by hand after.
	failFlagged := func(tag, class string, flag bool) string {
		t.Helper()
		queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
		scope := "flagged-replay-" + tag
		now := time.Now().UTC().Truncate(time.Microsecond)
		gen := flaggedFailSeedScope(t, ctx, db, scope, now)
		id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainSupplyChainImpact), now)
		intent := claimProofItem(t, ctx, queue, id)
		if flag {
			flagProofItem(t, ctx, db, id, "")
		}
		if err := queue.Fail(ctx, intent, flaggedFailClassError{class: class}); err != nil {
			t.Fatalf("%s: Fail() error = %v", tag, err)
		}
		if row := readFlaggedFailRow(t, ctx, db, id); row.status != "dead_letter" {
			t.Fatalf("%s: seed status = %q, want dead_letter", tag, row.status)
		}
		return id
	}
	requireConsumed := func(tag, id string) {
		t.Helper()
		row := readFlaggedFailRow(t, ctx, db, id)
		if row.status != "pending" {
			t.Fatalf("%s: status = %q, want pending", tag, row.status)
		}
		if row.flag {
			t.Fatalf("%s: flag still set, want consumed", tag)
		}
	}

	// Recovery replay and its bounded drain variant.
	recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: db})
	for _, tc := range []struct {
		tag   string
		limit int
	}{
		{"recovery", 0},
		{"bounded", 10},
	} {
		id := failFlagged(tc.tag, unsafe, true)
		result, err := recoveryStore.ReplayFailedWorkItems(ctx, recovery.ReplayFilter{
			Stage: recovery.StageReducer, ScopeIDs: []string{"flagged-replay-" + tc.tag}, Limit: tc.limit,
		}, time.Now().UTC())
		if err != nil {
			t.Fatalf("%s replay error = %v", tc.tag, err)
		}
		if result.Replayed != 1 {
			t.Fatalf("%s replayed %d rows, want 1", tc.tag, result.Replayed)
		}
		requireConsumed(tc.tag, id)
	}

	// Retouch of a flagged unsafe dead letter.
	retouchID := failFlagged("retouch", unsafe, true)
	retouchQueue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
	if _, err := retouchQueue.RetouchWorkItem(ctx, retouchID); err != nil {
		t.Fatalf("retouch error = %v", err)
	}
	requireConsumed("retouch", retouchID)

	// Holder fan-out reopen of a flagged safe dead letter. A safe fail with
	// the flag reopens at once, so the dead letter is failed unflagged and
	// then flagged by hand: the reopen must consume it either way.
	fanoutID := failFlagged("fanout", safe, false)
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET cross_scope_replay_required = TRUE WHERE work_item_id = $1`, fanoutID); err != nil {
		t.Fatalf("flag fanout row: %v", err)
	}
	fanout := supplyfanout.SupplyChainImpactFanOutStore{DB: postgres.SQLDB{DB: db}, LeaseOwner: "flagged-fail-proof"}
	reopen, err := fanout.ReopenHolderDetailed(ctx, "flagged-replay-fanout", supplychaincore.FanOutOrigin{
		SourceScopeID: "scope:replay", SourceGenerationID: "g", SourceIntentID: "i",
	})
	if err != nil {
		t.Fatalf("fanout reopen error = %v", err)
	}
	if reopen.Outcome != supplychaincore.FanOutDeadLetterReopened {
		t.Fatalf("fanout reopen outcome = %v, want dead_letter_reopened", reopen.Outcome)
	}
	requireConsumed("fanout", fanoutID)

	// Poison-liveness sweep on a crafted flagged safe dead letter. The
	// sweep's failure-class fence excludes every unsafe class, so a real
	// flagged row (always unsafe) never reaches it; this arm proves the
	// shared fragment clears the flag on the sweep's SET list regardless.
	sweepID := failFlagged("sweep", safe, false)
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET cross_scope_replay_required = TRUE WHERE work_item_id = $1`, sweepID); err != nil {
		t.Fatalf("flag sweep row: %v", err)
	}
	rows, err := db.QueryContext(ctx, poison.RecoverDeadLettersQuery, time.Now().UTC(), 3, 100, poison.ExcludedRecoveryFailureClasses())
	if err != nil {
		t.Fatalf("poison sweep error = %v", err)
	}
	swept := 0
	for rows.Next() {
		var workID, scopeID, genID, stage string
		if err := rows.Scan(&workID, &scopeID, &genID, &stage); err != nil {
			_ = rows.Close()
			t.Fatalf("scan swept row: %v", err)
		}
		swept++
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("sweep rows error = %v", err)
	}
	if swept == 0 {
		t.Fatal("poison sweep moved no rows, want the crafted flagged row")
	}
	requireConsumed("sweep", sweepID)
}
