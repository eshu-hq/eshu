// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// stampFenceRecorder records the one statement a stamp-seen fence runs and
// reports one affected row, so the store takes its matched path.
type stampFenceRecorder struct {
	query string
	args  []any
}

func (r *stampFenceRecorder) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.query, r.args = query, args
	return driver.RowsAffected(1), nil
}

func (r *stampFenceRecorder) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	panic("a stamp-seen fence that matched must not re-read its lease")
}

// decodedFanOutStamp is a stamp as a claimed pass sees it: FanOutStampJSON's
// bytes decoded into the bare map the intent payload carries.
func decodedFanOutStamp(t *testing.T, origin supplychaincore.FanOutOrigin) map[string]any {
	t.Helper()
	raw, err := supplychaincore.FanOutStampJSON(origin)
	if err != nil {
		t.Fatalf("stamp json: %v", err)
	}
	var stamp map[string]any
	if err := json.Unmarshal(raw, &stamp); err != nil {
		t.Fatalf("decode stamp: %v", err)
	}
	return stamp
}

// stampFenceArg decodes the seen-stamp argument a fence bound.
func stampFenceArg(t *testing.T, arg any) map[string]any {
	t.Helper()
	text, ok := arg.(string)
	if !ok {
		t.Fatalf("seen stamp argument = %T, want its JSON text", arg)
	}
	var stamp map[string]any
	if err := json.Unmarshal([]byte(text), &stamp); err != nil {
		t.Fatalf("decode seen stamp argument: %v", err)
	}
	return stamp
}

// TestFanOutStampSeenFencesBindOneCompareMode is the hermetic half of the
// #11757 ruling. The replay-flag clear and the stamp consume share one
// compare mode. Exact (the default, and every scoped or overlapping pass)
// binds the seen stamp with its fencing token and the mode false, so a
// same-origin arrival that moved only the token blocks both. Token-blind
// (a pass proven disjoint from the stamped set) binds the seen stamp without
// the token and the mode true. The SQL behaviour of each mode is proven
// live in TestClearReplayFlagLive.
func TestFanOutStampSeenFencesBindOneCompareMode(t *testing.T) {
	t.Parallel()

	origin := supplychaincore.FanOutOrigin{
		SourceScopeID:      "scope:src",
		SourceGenerationID: "gen-src",
		SourceIntentID:     "intent-src",
		CVEIDs:             []string{"CVE-2026-9001", "CVE-2026-9002"},
		FencingToken:       6,
	}
	seen := decodedFanOutStamp(t, origin)
	tokenFree := decodedFanOutStamp(t, origin)
	delete(tokenFree, supplychaincore.FanOutStampFencingTokenKey)

	claimedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	intent := reducercontract.Intent{IntentID: "holder-item", ClaimedAt: &claimedAt}

	type fence struct {
		name             string
		seenIdx, modeIdx int
		run              func(store SupplyChainImpactFanOutStore, ignoreToken bool) error
	}
	fences := []fence{
		{"replay-flag clear", 4, 5, func(store SupplyChainImpactFanOutStore, ignoreToken bool) error {
			cleared, err := store.ClearReplayFlagIfStampSeen(context.Background(), intent, seen, ignoreToken)
			if err == nil && !cleared {
				t.Error("replay-flag clear: matched row reported not cleared")
			}
			return err
		}},
		{"stamp consume", 7, 10, func(store SupplyChainImpactFanOutStore, ignoreToken bool) error {
			return store.UpdateFanOutState(context.Background(), intent, supplychaincore.FanOutState{
				ConsumeOrigin: true, ExpectedOrigin: seen, ExpectedOriginIgnoresToken: ignoreToken,
			})
		}},
	}
	for _, f := range fences {
		for _, ignoreToken := range []bool{false, true} {
			recorder := &stampFenceRecorder{}
			store := SupplyChainImpactFanOutStore{DB: recorder, LeaseOwner: "worker-1"}
			if err := f.run(store, ignoreToken); err != nil {
				t.Fatalf("%s ignoreToken=%v: %v", f.name, ignoreToken, err)
			}
			if len(recorder.args) <= f.modeIdx {
				t.Fatalf("%s: bound %d arguments, want the compare mode at $%d", f.name, len(recorder.args), f.modeIdx+1)
			}
			if mode, ok := recorder.args[f.modeIdx].(bool); !ok || mode != ignoreToken {
				t.Errorf("%s: compare mode bound %v (%T), want %v", f.name, recorder.args[f.modeIdx], recorder.args[f.modeIdx], ignoreToken)
			}
			bound := stampFenceArg(t, recorder.args[f.seenIdx])
			want := seen
			if ignoreToken {
				want = tokenFree
			}
			if !reflect.DeepEqual(bound, want) {
				t.Errorf("%s ignoreToken=%v: seen stamp bound %v, want %v", f.name, ignoreToken, bound, want)
			}
		}
	}
	// Seen is the claim's own decoded payload; a fence must not mutate it.
	if _, ok := seen[supplychaincore.FanOutStampFencingTokenKey]; !ok {
		t.Error("a fence deleted the token from the caller's seen stamp")
	}
}
