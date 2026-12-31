// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11173 disposable PostgreSQL 18 proof, on the production bootstrap schema, that a flagged retry strips payload.fanout_origin while keeping fanout_owed, fanout_remaining and every other key, for all three enrolled non-counting classes plus one counting class; unflagged retries keep the stamp; non-SCI payloads stay byte-identical; both concurrent flag/retry orders resolve with the lease fence intact; the next claim after a flagged retry runs the full pass; and EXPLAIN (ANALYZE, BUFFERS) shows the retry/fail UPDATEs keep their key probe with no plan regression; local run about 60s on postgres:18, timings logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"bytes"
	"context"
	"database/sql"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossscope "github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// stripProofPayload is the stamped one-hop payload every #11173 arm seeds:
// the stamp plus the keys the strip must preserve.
const stripProofPayload = `{"fanout_origin": {"scope_id":"scope:origin","generation_id":"g-origin","intent_id":"i-origin","cve_ids":["CVE-2026-0001"]}, "fanout_owed": true, "fanout_remaining": ["holder-1"], "proof_sentinel": "keep-me"}`

// seedStripItem seeds a claimed supply_chain_impact item carrying the stamped
// payload, and returns its id and intent.
func seedStripItem(t *testing.T, ctx context.Context, db *sql.DB, queue ReducerQueue, tag string) (string, reducercontract.Intent) {
	t.Helper()
	scope := "strip-" + tag
	now := time.Now().UTC().Truncate(time.Microsecond)
	gen := flaggedFailSeedScope(t, ctx, db, scope, now)
	id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainSupplyChainImpact), now)
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET payload = $2::jsonb WHERE work_item_id = $1`, id, stripProofPayload); err != nil {
		t.Fatalf("%s: stamp payload: %v", tag, err)
	}
	return id, claimProofItem(t, ctx, queue, id)
}

// TestFlaggedRetryStripsFanoutOriginLive proves the #11173 retry arm for
// every retry class: the three enrolled non-counting classes plus one
// counting class. A flagged retry strips fanout_origin, keeps fanout_owed,
// fanout_remaining and the sentinel, and consumes the flag.
func TestFlaggedRetryStripsFanoutOriginLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})

	classes := []struct {
		name  string
		class string
		cause func(scope, gen string) error
	}{
		{
			"sbom_attachment_not_ready", supplychaincore.SBOMAttachmentNotReadyFailureClass,
			func(_, _ string) error {
				return flaggedFailRetryError{class: supplychaincore.SBOMAttachmentNotReadyFailureClass}
			},
		},
		{
			"cross_scope_producer_not_ready", crossscope.ProducerNotReadyFailureClass,
			func(scope, gen string) error {
				// The real readiness error, so the park path runs.
				return crossscope.NewProducerNotReadyError(reducer.DomainSupplyChainImpact, scope, gen,
					[]reducercontract.Domain{reducercontract.DomainSBOMAttestationAttachment})
			},
		},
		{
			"write_superseded", supplychaincore.SupplyChainImpactWriteSupersededFailureClass,
			func(_, _ string) error {
				return flaggedFailRetryError{class: supplychaincore.SupplyChainImpactWriteSupersededFailureClass}
			},
		},
		{
			"counting", "proof_counting_retry",
			func(_, _ string) error { return flaggedFailRetryError{class: "proof_counting_retry"} },
		},
	}
	for _, tc := range classes {
		t.Run(tc.name, func(t *testing.T) {
			id, intent := seedStripItem(t, ctx, db, queue, "retry-"+tc.name)
			flagProofItem(t, ctx, db, id, "")
			if err := queue.Fail(ctx, intent, tc.cause("strip-retry-"+tc.name, "g")); err != nil {
				t.Fatalf("Fail() error = %v", err)
			}
			row := readFlaggedFailRow(t, ctx, db, id)
			if row.status != "retrying" {
				t.Fatalf("status = %q, want retrying", row.status)
			}
			if row.flag {
				t.Fatal("cross_scope_replay_required = true, want consumed")
			}
			if row.hasStamp {
				t.Fatal("fanout_origin still present, want stripped")
			}
			if !row.owed {
				t.Fatal("fanout_owed lost, want preserved")
			}
			if !row.remaining.Valid || row.remaining.String != `["holder-1"]` {
				t.Fatalf("fanout_remaining = %+v, want [holder-1] preserved", row.remaining)
			}
			if !strings.Contains(string(row.payload), `"proof_sentinel": "keep-me"`) {
				t.Fatalf("sentinel lost: %s", row.payload)
			}
			if row.failureClass != tc.class {
				t.Fatalf("failure_class = %q, want %q", row.failureClass, tc.class)
			}
		})
	}
}

// TestUnflaggedRetryKeepsFanoutOriginLive proves the #11173 gate: the same
// retry on an unflagged stamped row keeps the stamp intact for the one hop.
func TestUnflaggedRetryKeepsFanoutOriginLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})

	id, intent := seedStripItem(t, ctx, db, queue, "unflagged")
	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: "proof_counting_retry"}); err != nil {
		t.Fatalf("Fail() error = %v", err)
	}
	row := readFlaggedFailRow(t, ctx, db, id)
	if row.status != "retrying" {
		t.Fatalf("status = %q, want retrying", row.status)
	}
	if !row.hasStamp {
		t.Fatal("fanout_origin stripped on an unflagged retry, want kept")
	}
	if !row.owed {
		t.Fatal("fanout_owed lost, want preserved")
	}
}

// TestNonSCIRetryPayloadByteIdenticalLive proves the #11173 strip is a no-op
// off the supply-chain lane: a flagged retry on a workload row leaves the
// payload byte-identical while still consuming the flag.
func TestNonSCIRetryPayloadByteIdenticalLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainWorkloadMaterialization, nil, &bytes.Buffer{})

	scope := "strip-generic"
	now := time.Now().UTC().Truncate(time.Microsecond)
	gen := flaggedFailSeedScope(t, ctx, db, scope, now)
	id := flaggedFailSeedItem(t, ctx, db, scope, gen, string(reducer.DomainWorkloadMaterialization), now)
	payload := `{"tranches": [{"repo": "r", "shas": ["a", "b"]}], "proof_sentinel": "keep-me"}`
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET payload = $2::jsonb WHERE work_item_id = $1`, id, payload); err != nil {
		t.Fatalf("seed payload: %v", err)
	}
	intent := claimProofItem(t, ctx, queue, id)
	var before string
	if err := db.QueryRowContext(ctx, `SELECT payload::text FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&before); err != nil {
		t.Fatalf("read payload before: %v", err)
	}
	flagProofItem(t, ctx, db, id, "")

	if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: "proof_counting_retry"}); err != nil {
		t.Fatalf("Fail() error = %v", err)
	}
	var after string
	if err := db.QueryRowContext(ctx, `SELECT payload::text FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&after); err != nil {
		t.Fatalf("read payload after: %v", err)
	}
	if before != after {
		t.Fatalf("payload changed:\nbefore: %s\nafter:  %s", before, after)
	}
	if row := readFlaggedFailRow(t, ctx, db, id); row.flag {
		t.Fatal("cross_scope_replay_required = true, want consumed")
	}
}

// TestFlaggedRetryConcurrentFlagRaceLive drives both flag/retry orders
// deterministically and then races them for real: whichever lands first, the
// row ends retrying with its lease released, the flag consumed, and the
// strip state matching the winner. A second Fail on the spent lease is
// rejected.
func TestFlaggedRetryConcurrentFlagRaceLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
	retry := func(tag string) (string, reducercontract.Intent) {
		return seedStripItem(t, ctx, db, queue, tag)
	}
	fail := func(id string, intent reducercontract.Intent) {
		t.Helper()
		if err := queue.Fail(ctx, intent, flaggedFailRetryError{class: "proof_counting_retry"}); err != nil {
			t.Fatalf("%s: Fail() error = %v", id, err)
		}
	}

	// Order A, deterministic: the flag lands first, so the retry strips.
	idA, intentA := retry("race-a")
	flagProofItem(t, ctx, db, idA, "")
	fail(idA, intentA)
	if row := readFlaggedFailRow(t, ctx, db, idA); !row.hasStamp {
		t.Log("order A stripped as expected")
	} else {
		t.Fatal("order A kept the stamp, want stripped")
	}

	// Order B, deterministic: the retry lands first, so the late flag finds
	// no claimed row and the stamp stays for the one hop.
	idB, intentB := retry("race-b")
	fail(idB, intentB)
	res, err := db.ExecContext(ctx, `
UPDATE fact_work_items SET cross_scope_replay_required = TRUE
WHERE work_item_id = $1 AND status IN ('claimed', 'running')`, idB)
	if err != nil {
		t.Fatalf("order B flag: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("order B flag matched %d rows, want 0 (row already retrying)", n)
	}
	rowB := readFlaggedFailRow(t, ctx, db, idB)
	if !rowB.hasStamp || rowB.flag {
		t.Fatalf("order B: stamp/flag = %v/%v, want kept/false", rowB.hasStamp, rowB.flag)
	}

	// True concurrency: hold the row, race the retry against the flag, and
	// require a consistent landing either way.
	idC, intentC := retry("race-c")
	retryDB := openFlaggedFailClaimerDB(t, ctx, db)
	flagDB := openFlaggedFailClaimerDB(t, ctx, db)
	retryQueue := flaggedFailProofQueue(retryDB, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})
	release := holdFlaggedFailRow(t, ctx, db, idC)
	var wg sync.WaitGroup
	var retryErr, flagErr error
	var matched int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		retryErr = retryQueue.Fail(ctx, intentC, flaggedFailRetryError{class: "proof_counting_retry"})
	}()
	go func() {
		defer wg.Done()
		result, err := flagDB.ExecContext(ctx, `
UPDATE fact_work_items SET cross_scope_replay_required = TRUE
WHERE work_item_id = $1 AND status IN ('claimed', 'running')`, idC)
		if err != nil {
			flagErr = err
			return
		}
		matched, flagErr = result.RowsAffected()
	}()
	awaitFlaggedFailLockWaiters(t, ctx, db, 2)
	release()
	wg.Wait()
	if retryErr != nil {
		t.Fatalf("concurrent retry error = %v", retryErr)
	}
	if flagErr != nil {
		t.Fatalf("concurrent flag error = %v", flagErr)
	}
	rowC := readFlaggedFailRow(t, ctx, db, idC)
	if rowC.status != "retrying" {
		t.Fatalf("concurrent status = %q, want retrying", rowC.status)
	}
	if rowC.flag {
		t.Fatal("concurrent flag still set, want consumed")
	}
	if rowC.leaseOwner.Valid || rowC.claimUntil.Valid {
		t.Fatal("concurrent lease still held, want released")
	}
	// The strip state must match the winner: a matched flag means the flag
	// won and the retry stripped; zero matches means the retry won and the
	// stamp stayed.
	if matched == 1 && rowC.hasStamp {
		t.Fatal("flag won but the stamp survived, want stripped")
	}
	if matched == 0 && !rowC.hasStamp {
		t.Fatal("retry won but the stamp is gone, want kept")
	}
	t.Logf("concurrent race: flag matched %d rows, stamp present = %v", matched, rowC.hasStamp)

	// The spent lease rejects a second Fail on the same intent.
	if err := queue.Fail(ctx, intentC, flaggedFailRetryError{class: "proof_counting_retry"}); err != ErrReducerClaimRejected {
		t.Fatalf("second Fail() error = %v, want ErrReducerClaimRejected", err)
	}
}

// TestFlaggedRetryClaimRunsFullPassLive is the handler-level proof: after
// claim, flag, and a non-counting retry, the next claim carries no stamp, so
// fanOutOneHop is false by construction and the pass runs full. The
// unflagged control keeps its stamp into the next claim.
func TestFlaggedRetryClaimRunsFullPassLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})

	nextClaimPayload := func(id string) reducercontract.Intent {
		t.Helper()
		// The retry timer parks the row in the future; the proof advances
		// it instead of sleeping through the delay.
		if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET visible_at = now() - interval '1 second' WHERE work_item_id = $1`, id); err != nil {
			t.Fatalf("%s: advance visible_at: %v", id, err)
		}
		intent, claimed, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("%s: Claim() error = %v", id, err)
		}
		if !claimed || intent.IntentID != id {
			t.Fatalf("%s: Claim() = %q/%v, want the retried row", id, intent.IntentID, claimed)
		}
		return intent
	}

	// Flagged arm: the next claim has no stamp, so the one-hop rule (stamp
	// required) cannot fire.
	flaggedID, flaggedIntent := seedStripItem(t, ctx, db, queue, "fullpass")
	flagProofItem(t, ctx, db, flaggedID, "")
	if err := queue.Fail(ctx, flaggedIntent, flaggedFailRetryError{class: supplychaincore.SupplyChainImpactWriteSupersededFailureClass}); err != nil {
		t.Fatalf("flagged Fail() error = %v", err)
	}
	next := nextClaimPayload(flaggedID)
	if _, ok := next.Payload[supplychaincore.PayloadKeyFanOutOrigin]; ok {
		t.Fatal("next claim still stamped after a flagged retry, want the full pass")
	}
	if owed, _ := next.Payload[supplychaincore.PayloadKeyFanOutOwed].(bool); !owed {
		t.Fatal("next claim lost fanout_owed, want preserved")
	}
	if next.AttemptCount != 1 {
		t.Fatalf("next claim attempt = %d, want the kept non-counting 1", next.AttemptCount)
	}

	// Unflagged control: the next claim keeps the stamp, so the one hop
	// still fires there.
	controlID, controlIntent := seedStripItem(t, ctx, db, queue, "fullpass-control")
	if err := queue.Fail(ctx, controlIntent, flaggedFailRetryError{class: supplychaincore.SupplyChainImpactWriteSupersededFailureClass}); err != nil {
		t.Fatalf("control Fail() error = %v", err)
	}
	control := nextClaimPayload(controlID)
	if _, ok := control.Payload[supplychaincore.PayloadKeyFanOutOrigin]; !ok {
		t.Fatal("control claim lost its stamp, want the one hop preserved")
	}
}

// quotedLiteralPattern matches one single-quoted SQL literal in a plan line.
var quotedLiteralPattern = regexp.MustCompile(`'[^']*'`)

// TestFailRetryExplainNoPlanRegressionLive explains the shipped retry and
// fail UPDATEs (flagged and unflagged binds) and requires the same key probe
// on both arms: the SET lists grew, but the WHERE fences did not move, so
// the plans cannot regress. Timings are logged for the record, never gated.
func TestFailRetryExplainNoPlanRegressionLive(t *testing.T) {
	ctx, db := openFlaggedFailProofDB(t)
	queue := flaggedFailProofQueue(db, reducer.DomainSupplyChainImpact, nil, &bytes.Buffer{})

	explain := func(tag, query string, forceIndex bool, args ...any) string {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("%s: begin: %v", tag, err)
		}
		defer func() { _ = tx.Rollback() }()
		if forceIndex {
			// The proof table holds a handful of rows, where the
			// planner correctly prefers a sequential scan; forcing
			// the index proves the fence still admits the key probe
			// the hot path uses at scale.
			if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
				t.Fatalf("%s: force index: %v", tag, err)
			}
		}
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("%s: explain: %v", tag, err)
		}
		defer func() { _ = rows.Close() }()
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s: scan plan: %v", tag, err)
			}
			plan.WriteString(line + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: plan rows: %v", tag, err)
		}
		t.Logf("%s plan:\n%s", tag, plan.String())
		return plan.String()
	}
	requireKeyProbe := func(tag, plan string) {
		t.Helper()
		if strings.Contains(plan, "Seq Scan on fact_work_items") {
			t.Fatalf("%s planned a sequential heap scan with the index forced:\n%s", tag, plan)
		}
		if !strings.Contains(plan, "Index Scan using fact_work_items") {
			t.Fatalf("%s missed the work-items key probe:\n%s", tag, plan)
		}
	}
	// planShape keeps the node structure of a plan: one node-type line per
	// plan line, with costs, timings, buffers, and row counts stripped.
	planShape := func(plan string) string {
		var shape strings.Builder
		for _, line := range strings.Split(plan, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "Buffers:") ||
				strings.HasPrefix(line, "Planning") || strings.HasPrefix(line, "Execution") ||
				strings.HasPrefix(line, "Filter:") || strings.HasPrefix(line, "Rows Removed") ||
				strings.HasPrefix(line, "Storage:") || strings.HasPrefix(line, "Trigger ") {
				continue
			}
			if i := strings.Index(line, "  ("); i >= 0 {
				line = line[:i]
			}
			// An EXPLAIN with bound arguments inlines the probed work_item_id
			// into Index Cond; the flagged and plain rows carry different
			// ids, so compare the condition's shape, not its literals.
			line = quotedLiteralPattern.ReplaceAllString(line, "'?'")
			shape.WriteString(line + "\n")
		}
		return shape.String()
	}

	// One flagged row and one unflagged row, both claimed.
	flaggedID, flaggedIntent := seedStripItem(t, ctx, db, queue, "explain-flagged")
	flagProofItem(t, ctx, db, flaggedID, "")
	plainID, plainIntent := seedStripItem(t, ctx, db, queue, "explain-plain")
	now := time.Now().UTC()

	unsafe := recovery.UnsafeReplayFailureClasses()
	failArgs := func(intent reducercontract.Intent) []any {
		return []any{now, "retry_exhausted", "proof", "proof", intent.IntentID, queue.LeaseOwner, ClaimedAtValue(intent), unsafe}
	}
	retryArgs := func(intent reducercontract.Intent) []any {
		return []any{now, "proof_counting_retry", "proof", "proof", now.Add(time.Minute), intent.IntentID, queue.LeaseOwner, ClaimedAtValue(intent), "proof_reason"}
	}

	// The fences still admit the key probe on both arms of both
	// statements (the SET lists grew; the WHERE lists did not move).
	requireKeyProbe("fail/flagged", explain("fail/flagged", FailReducerWorkQuery, true, failArgs(flaggedIntent)...))
	requireKeyProbe("fail/plain", explain("fail/plain", FailReducerWorkQuery, true, failArgs(plainIntent)...))
	requireKeyProbe("retry/flagged", explain("retry/flagged", RetryReducerWorkQuery, true, retryArgs(flaggedIntent)...))
	requireKeyProbe("retry/plain", explain("retry/plain", RetryReducerWorkQuery, true, retryArgs(plainIntent)...))

	// The planner's free choice plans the flagged and unflagged binds of
	// each statement identically: the new CASEs cost evaluation only.
	failFlagged := explain("fail-shape/flagged", FailReducerWorkQuery, false, failArgs(flaggedIntent)...)
	failPlain := explain("fail-shape/plain", FailReducerWorkQuery, false, failArgs(plainIntent)...)
	if planShape(failFlagged) != planShape(failPlain) {
		t.Fatalf("fail plan shape differs by flag:\nflagged:\n%s\nplain:\n%s", failFlagged, failPlain)
	}
	retryFlagged := explain("retry-shape/flagged", RetryReducerWorkQuery, false, retryArgs(flaggedIntent)...)
	retryPlain := explain("retry-shape/plain", RetryReducerWorkQuery, false, retryArgs(plainIntent)...)
	if planShape(retryFlagged) != planShape(retryPlain) {
		t.Fatalf("retry plan shape differs by flag:\nflagged:\n%s\nplain:\n%s", retryFlagged, retryPlain)
	}

	// The explained UPDATEs rolled back: both rows are still claimed.
	for _, id := range []string{flaggedID, plainID} {
		if row := readFlaggedFailRow(t, ctx, db, id); row.status != "claimed" {
			t.Fatalf("%s status = %q after rollback, want claimed", id, row.status)
		}
	}
}
