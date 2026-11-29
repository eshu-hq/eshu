// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// stampOriginWithCVEs is a fan-out origin that changed two CVEs, listed
// unsorted with a duplicate, so the tests pin the sort/de-duplication.
func stampOriginWithCVEs() supplychaincore.FanOutOrigin {
	return supplychaincore.FanOutOrigin{
		SourceScopeID:      "scope:src",
		SourceGenerationID: "gen-src",
		SourceIntentID:     "intent-src",
		CVEIDs:             []string{"CVE-2026-9002", "CVE-2026-9001", "CVE-2026-9002"},
	}
}

// fanOutStampCVEs reads the stamped CVE set back from an item.
func fanOutStampCVEs(t *testing.T, ctx context.Context, db *sql.DB, id string) (cves []string, present bool) {
	t.Helper()
	var raw []byte
	var isNull bool
	if err := db.QueryRowContext(ctx, `SELECT payload->'fanout_origin'->'cves', payload->'fanout_origin'->'cves' IS NULL FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&raw, &isNull); err != nil {
		t.Fatalf("read stamp cves: %v", err)
	}
	if isNull {
		return nil, false
	}
	// Decode through the same jsonb array the writer stored.
	rows, err := db.QueryContext(ctx, `SELECT x FROM jsonb_array_elements_text($1::jsonb) AS x ORDER BY x`, string(raw))
	if err != nil {
		t.Fatalf("decode stamp cves: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan stamp cve: %v", err)
		}
		cves = append(cves, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate stamp cves: %v", err)
	}
	return cves, true
}

// TestReopenHolderStampsSortedCVEIDsLive pins the #9740 stamp: a reopen
// carries the changed CVE ids sorted and de-duplicated on fanout_origin.
func TestReopenHolderStampsSortedCVEIDsLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	store := fanOutLiveStore(db)
	fanOutSeedScope(t, ctx, db, "holder-stamp", "g1")
	id := fanOutSeedItem(t, ctx, db, "holder-stamp", "g1")
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET status='succeeded' WHERE work_item_id=$1`, id); err != nil {
		t.Fatalf("settle item: %v", err)
	}
	if _, err := store.ReopenHolder(ctx, "holder-stamp", stampOriginWithCVEs()); err != nil {
		t.Fatalf("ReopenHolder() error = %v", err)
	}
	got, present := fanOutStampCVEs(t, ctx, db, id)
	if !present {
		t.Fatal("no cves key on the reopened stamp")
	}
	want := []string{"CVE-2026-9001", "CVE-2026-9002"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stamp cves = %v, want sorted de-duplicated %v", got, want)
	}
}

// TestEnqueueMissingHolderStampsNoCVEIDsLive pins the establishing-pass rule:
// an enqueued holder item stamps the origin without its CVE set, so the first
// pass of the generation always runs full.
func TestEnqueueMissingHolderStampsNoCVEIDsLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	store := fanOutLiveStore(db)
	fanOutSeedScope(t, ctx, db, "holder-enq", "g1")
	outcome, err := store.ReopenHolder(ctx, "holder-enq", stampOriginWithCVEs())
	if err != nil || outcome != supplychaincore.FanOutEnqueued {
		t.Fatalf("outcome=%q err=%v, want enqueued", outcome, err)
	}
	id := fanOutItemID("holder-enq", fanOutGen("holder-enq", "g1"))
	if _, present := fanOutStampCVEs(t, ctx, db, id); present {
		t.Fatal("enqueued stamp carries a cves key: the establishing pass must run full")
	}
	if got := fanOutItem(t, ctx, db, id); got.originSrc != "scope:src" {
		t.Fatalf("enqueued stamp source = %q, want scope:src", got.originSrc)
	}
}

// TestClearReplayFlagLive walks the #9740 conditional clear and its two
// compare modes (#11757): the seen stamp clears the flag; (a) a token-only
// restamp blocks the exact clear and the exact consume; (b) the same state
// clears and consumes token-blind; (c) an A-B-A (origin O, a different origin
// X, O again) leaves X's stamp, which blocks the clear in both modes; a kept
// flag reruns the pass once; and a lost lease is an error.
func TestClearReplayFlagLive(t *testing.T) {
	ctx, db := fanOutLiveDB(t)
	store := fanOutLiveStore(db)
	fanOutSeedScope(t, ctx, db, "holder-clr", "g1")
	id := fanOutSeedItem(t, ctx, db, "holder-clr", "g1")
	queue := fanOutLiveQueue(db)
	intent, ok, err := queue.Claim(ctx)
	if err != nil || !ok || intent.IntentID != id {
		t.Fatalf("claim = %v %v %v", intent.IntentID, ok, err)
	}
	origin := stampOriginWithCVEs()
	origin.FencingToken = 6
	if _, err := store.ReopenHolder(ctx, "holder-clr", origin); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := fanOutItem(t, ctx, db, id); !got.flag {
		t.Fatalf("flagged item = %+v, want the replay flag set", got)
	}
	// The stamp as the claim decodes it: JSON numbers arrive as float64.
	seen := map[string]any{
		"scope_id": "scope:src", "generation_id": "gen-src", "intent_id": "intent-src",
		"cves": []any{"CVE-2026-9001", "CVE-2026-9002"}, "fencing_token": float64(6),
	}
	cleared, err := store.ClearReplayFlagIfStampSeen(ctx, intent, seen, false)
	if err != nil || !cleared {
		t.Fatalf("clear = %v err = %v, want the seen stamp to clear", cleared, err)
	}
	if got := fanOutItem(t, ctx, db, id); got.flag {
		t.Fatalf("cleared item = %+v, want the replay flag gone and the item still claimed", got)
	}
	if got, present := fanOutStampCVEs(t, ctx, db, id); !present || !reflect.DeepEqual(got, []string{"CVE-2026-9001", "CVE-2026-9002"}) {
		t.Fatalf("stamp after clear = %v present = %v, want the stamp intact for the consume step", got, present)
	}

	// (a) The same origin commits again while the pass runs (#11757): the
	// in-flight reopen flags the row again and merges only its newer fencing
	// token into the stamp. The token is the arrival witness, so the exact
	// compare (every scoped or overlapping pass) keeps the flag and the stamp.
	rerunOrigin := origin
	rerunOrigin.FencingToken = 27
	if out, err := store.ReopenHolder(ctx, "holder-clr", rerunOrigin); err != nil || out != supplychaincore.FanOutReplayFlagged {
		t.Fatalf("same-origin reopen = %q %v, want replay_flagged", out, err)
	}
	if got := fanOutItem(t, ctx, db, id); !got.flag || clearStoredToken(t, ctx, db, id) != 27 {
		t.Fatalf("same-origin item = %+v token = %d, want the flag set again and the stamp carrying token 27", got, clearStoredToken(t, ctx, db, id))
	}
	cleared, err = store.ClearReplayFlagIfStampSeen(ctx, intent, seen, false)
	if err != nil || cleared {
		t.Fatalf("exact clear after a token-only restamp = %v err = %v, want a no-op", cleared, err)
	}
	if err := store.UpdateFanOutState(ctx, intent, supplychaincore.FanOutState{ConsumeOrigin: true, ExpectedOrigin: seen}); err != nil {
		t.Fatalf("exact consume after a token-only restamp: %v", err)
	}
	if got := fanOutItem(t, ctx, db, id); !got.flag || clearStoredToken(t, ctx, db, id) != 27 {
		t.Fatalf("after the exact fences item = %+v token = %d, want the flag and the token-27 stamp kept", got, clearStoredToken(t, ctx, db, id))
	}

	// (b) The same state under the token-blind compare (a pass proven
	// disjoint from the stamped set): the clear matches and the consume
	// deletes the stamp.
	cleared, err = store.ClearReplayFlagIfStampSeen(ctx, intent, seen, true)
	if err != nil || !cleared {
		t.Fatalf("token-blind clear after a token-only restamp = %v err = %v, want the seen stamp to clear", cleared, err)
	}
	if got := fanOutItem(t, ctx, db, id); got.flag {
		t.Fatalf("token-blind clear item = %+v, want the replay flag cleared", got)
	}
	if err := store.UpdateFanOutState(ctx, intent, supplychaincore.FanOutState{ConsumeOrigin: true, ExpectedOrigin: seen, ExpectedOriginIgnoresToken: true}); err != nil {
		t.Fatalf("token-blind consume: %v", err)
	}
	if got, present := fanOutStampCVEs(t, ctx, db, id); present {
		t.Fatalf("stamp after the token-blind consume = %v, want it consumed", got)
	}

	// (c) A-B-A: O stamps the row and the pass sees O. A different origin X
	// flags the row (the merge takes X's identity and the set union), then O
	// returns. X's stamp covers O's set, so O's reopen writes nothing: X's
	// stamp stays and the row version is unchanged. Both modes then see a
	// newer stamp and keep the flag.
	if out, err := store.ReopenHolder(ctx, "holder-clr", origin); err != nil || out != supplychaincore.FanOutReplayFlagged {
		t.Fatalf("O reopen = %q %v, want replay_flagged", out, err)
	}
	if cleared, err = store.ClearReplayFlagIfStampSeen(ctx, intent, seen, false); err != nil || !cleared {
		t.Fatalf("clear of O's own stamp = %v err = %v, want it cleared", cleared, err)
	}
	x := supplychaincore.FanOutOrigin{SourceScopeID: "scope:x", SourceGenerationID: "gen-x", SourceIntentID: "intent-x", CVEIDs: []string{"CVE-2026-9001"}, FencingToken: 13}
	if out, err := store.ReopenHolder(ctx, "holder-clr", x); err != nil || out != supplychaincore.FanOutReplayFlagged {
		t.Fatalf("X reopen = %q %v, want replay_flagged", out, err)
	}
	xmin := clearRowXmin(t, ctx, db, id)
	if out, err := store.ReopenHolder(ctx, "holder-clr", rerunOrigin); err != nil || out != supplychaincore.FanOutPendingNoop {
		t.Fatalf("O(t27) reopen after X = %q %v, want pending_noop", out, err)
	}
	if got := fanOutItem(t, ctx, db, id); got.originSrc != "scope:x" || !got.flag {
		t.Fatalf("after O returns item = %+v, want X's stamp and the flag kept", got)
	}
	if after := clearRowXmin(t, ctx, db, id); after != xmin {
		t.Fatalf("O's covered reopen rewrote the row: xmin %s -> %s", xmin, after)
	}
	for _, ignoreToken := range []bool{false, true} {
		if cleared, err = store.ClearReplayFlagIfStampSeen(ctx, intent, seen, ignoreToken); err != nil || cleared {
			t.Fatalf("clear ignoreToken=%v over X's stamp = %v err = %v, want a no-op that keeps the flag", ignoreToken, cleared, err)
		}
	}
	if got := fanOutItem(t, ctx, db, id); !got.flag {
		t.Fatalf("A-B-A item = %+v, want the replay flag kept", got)
	}

	// The kept flag still reruns the pass once: the ack returns the item to
	// pending, and the rerun consumes the newer stamp and succeeds.
	if err := queue.Ack(ctx, intent, reducercontract.Result{}); err != nil {
		t.Fatalf("ack: %v", err)
	}
	if got := fanOutItem(t, ctx, db, id); got.status != "pending" || got.flag {
		t.Fatalf("after its own ack = %+v, want pending with the flag consumed into the rerun", got)
	}
	rerun, ok, err := queue.Claim(ctx)
	if err != nil || !ok || rerun.AttemptCount != 1 {
		t.Fatalf("rerun claim = %v %v attempt=%d", ok, err, rerun.AttemptCount)
	}
	if err := queue.Ack(ctx, rerun, reducercontract.Result{}); err != nil {
		t.Fatalf("rerun ack: %v", err)
	}
	if got := fanOutItem(t, ctx, db, id); got.status != "succeeded" {
		t.Fatalf("after the rerun = %+v, want succeeded", got)
	}

	// A lost lease is an error, not a silent no-op: another worker owns the
	// item and will redo the pass.
	other := intent
	other.Payload = map[string]any{}
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET lease_owner='someone-else' WHERE work_item_id=$1`, id); err != nil {
		t.Fatalf("steal lease: %v", err)
	}
	if _, err := store.ClearReplayFlagIfStampSeen(ctx, other, seen, false); err == nil {
		t.Fatal("clear with a lost lease = nil, want the lease error")
	}
}

// clearStoredToken reads the fencing token of a work item's stored stamp.
func clearStoredToken(t *testing.T, ctx context.Context, db *sql.DB, id string) int64 {
	t.Helper()
	var token sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT (payload->'fanout_origin'->>'fencing_token')::bigint FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&token); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	return token.Int64
}

// clearRowXmin reads a work item's row version.
func clearRowXmin(t *testing.T, ctx context.Context, db *sql.DB, id string) string {
	t.Helper()
	var xmin string
	if err := db.QueryRowContext(ctx, `SELECT xmin::text FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&xmin); err != nil {
		t.Fatalf("read xmin: %v", err)
	}
	return xmin
}
