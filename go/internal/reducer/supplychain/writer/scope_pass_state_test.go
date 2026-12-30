// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// TestWriteSupplyChainImpactPartialPassRecordsScopePassState proves the
// durable half of #10389: an admitted partial pass records the scope's
// per-scope pass state in the same write transaction, so the status reader
// sees stuck scopes from durable state, not the process-local headroom
// tracker.
func TestWriteSupplyChainImpactPartialPassRecordsScopePassState(t *testing.T) {
	t.Parallel()

	inserts := &testutil.FakeExecer{}
	beginner := newFakeImpactBeginner(inserts)
	write := retractTestWrite()
	write.PartialEvidence = true
	write.PartialCauses = []string{"evidence_budget"}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

	_, err := writer.RunSupplyChainImpactTx(context.Background(), beginner, write, nil, nil, nil, writer.ProtectedScanImpactPublicationSet{}, false, now)
	if err != nil {
		t.Fatalf("runSupplyChainImpactTx() error = %v", err)
	}
	call := findExecCallByQuery(beginner.state.all, writer.SupplyChainImpactScopePassStateQuery)
	if call == nil {
		t.Fatalf("no scope pass-state upsert in %d statements", len(beginner.state.all))
	}
	if got, want := call.Args[0], write.ScopeID; got != want {
		t.Fatalf("scope pass-state scope_id = %v, want %v", got, want)
	}
	if got, want := call.Args[2], true; got != want {
		t.Fatalf("scope pass-state partial = %v, want %v", got, want)
	}
}

// TestWriteSupplyChainImpactCompletePassClearsScopePassState proves the
// clearing half of #10389: a later complete pass for the scope clears the
// stuck state in the same transaction, so the degraded reason lifts.
func TestWriteSupplyChainImpactCompletePassClearsScopePassState(t *testing.T) {
	t.Parallel()

	inserts := &testutil.FakeExecer{}
	beginner := newFakeImpactBeginner(inserts)
	write := retractTestWrite()
	write.PartialEvidence = false
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

	_, err := writer.RunSupplyChainImpactTx(context.Background(), beginner, write, nil, nil, nil, writer.ProtectedScanImpactPublicationSet{}, false, now)
	if err != nil {
		t.Fatalf("runSupplyChainImpactTx() error = %v", err)
	}
	call := findExecCallByQuery(beginner.state.all, writer.SupplyChainImpactScopePassStateQuery)
	if call == nil {
		t.Fatalf("no scope pass-state upsert in %d statements", len(beginner.state.all))
	}
	if got, want := call.Args[2], false; got != want {
		t.Fatalf("scope pass-state partial = %v, want %v", got, want)
	}
	// A nil cause set must encode as an empty array, never NULL: the
	// column is NOT NULL and a NULL would fail the pass.
	causes, ok := call.Args[3].([]string)
	if !ok {
		t.Fatalf("scope pass-state causes = %T, want []string", call.Args[3])
	}
	if causes == nil || len(causes) != 0 {
		t.Fatalf("scope pass-state causes = %v, want an empty non-nil set", call.Args[3])
	}
}

// TestSupplyChainImpactScopePassStateQueryPinsFencingGuard pins the three
// load-bearing SQL choices in the scope pass-state upsert: the fencing-token
// guard orders passes by token (it does not fence across generations, see
// #10422), the COALESCE preserves the original partial_since across further
// partial passes, and the CASE branch carries a timestamptz cast. The
// query text is the contract here; the hermetic tests above locate the
// statement by const identity and would stay green if any choice were
// dropped. (Review F1 on #10389.)
func TestSupplyChainImpactScopePassStateQueryPinsFencingGuard(t *testing.T) {
	t.Parallel()

	if !strings.Contains(writer.SupplyChainImpactScopePassStateQuery, "fencing_token <= EXCLUDED.fencing_token") {
		t.Fatalf("scope pass-state upsert must guard on the fencing token (<=):\n%s", writer.SupplyChainImpactScopePassStateQuery)
	}
	if !strings.Contains(writer.SupplyChainImpactScopePassStateQuery, "COALESCE(supply_chain_impact_scope_pass_state.partial_since") {
		t.Fatalf("scope pass-state upsert must preserve the original partial_since:\n%s", writer.SupplyChainImpactScopePassStateQuery)
	}
	if !strings.Contains(writer.SupplyChainImpactScopePassStateQuery, "THEN $5::timestamptz ELSE NULL") {
		t.Fatalf("scope pass-state upsert must cast the CASE branch (unknown-type params resolve to text, rejected by timestamptz, 42804):\n%s", writer.SupplyChainImpactScopePassStateQuery)
	}
}

// TestWriteSupplyChainImpactScopedCompletePreservesScopePassState proves the
// #10426 P2 fix: a scoped complete pass re-derives only its stamped CVE
// subset, so it must not clear full-scope stuck state it never recomputed —
// it issues no pass-state upsert. A scoped partial still records below:
// truncation means the scope is partial whatever the scope mode.
func TestWriteSupplyChainImpactScopedCompletePreservesScopePassState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

	inserts := &testutil.FakeExecer{}
	beginner := newFakeImpactBeginner(inserts)
	complete := retractTestWrite()
	complete.PartialEvidence = false
	complete.ScopedCVEIDs = []string{"CVE-2026-1"}

	if _, err := writer.RunSupplyChainImpactTx(context.Background(), beginner, complete, nil, nil, nil, writer.ProtectedScanImpactPublicationSet{}, false, now); err != nil {
		t.Fatalf("runSupplyChainImpactTx() error = %v", err)
	}
	if call := findExecCallByQuery(beginner.state.all, writer.SupplyChainImpactScopePassStateQuery); call != nil {
		t.Fatalf("scoped complete pass must not write scope pass state, got %+v", call)
	}

	partial := retractTestWrite()
	partial.PartialEvidence = true
	partial.PartialCauses = []string{"evidence_budget"}
	partial.ScopedCVEIDs = []string{"CVE-2026-1"}

	inserts = &testutil.FakeExecer{}
	beginner = newFakeImpactBeginner(inserts)
	if _, err := writer.RunSupplyChainImpactTx(context.Background(), beginner, partial, nil, nil, nil, writer.ProtectedScanImpactPublicationSet{}, false, now); err != nil {
		t.Fatalf("runSupplyChainImpactTx() error = %v", err)
	}
	if call := findExecCallByQuery(beginner.state.all, writer.SupplyChainImpactScopePassStateQuery); call == nil {
		t.Fatalf("scoped partial pass must record scope pass state in %d statements", len(beginner.state.all))
	}
}

// TestSupplyChainImpactScopePassStateQueryPinsGenerationFence pins the
// #10422 fence clauses in the scope pass-state upsert: both the insert and
// the update path skip when a lifecycle-newer reader-visible generation
// exists, the fence decides once per statement, and the write's generation
// rides along as a bound parameter. Like the F1 guard test above, the query
// text is the contract; the live proof in the storage package proves the
// behavior against real SQL.
func TestSupplyChainImpactScopePassStateQueryPinsGenerationFence(t *testing.T) {
	t.Parallel()

	query := writer.SupplyChainImpactScopePassStateQuery
	for _, want := range []string{
		"WITH stale AS MATERIALIZED",
		"FROM scope_generations AS newer",
		"newer.generation_id <> $6",
		"newer.activated_at IS NOT NULL",
		"newer.status IN ('active', 'superseded')",
		"(newer.ingested_at, newer.generation_id) > (",
		"WHERE (SELECT NOT fenced FROM stale)",
		"AND (SELECT NOT fenced FROM stale)",
		"RETURNING 1",
		"SELECT (SELECT fenced FROM stale) AS fenced, (SELECT count(*) FROM up) AS recorded",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("scope pass-state upsert must pin the generation fence clause %q:\n%s", want, query)
		}
	}
}

// TestRecordScopePassStateSignalsFenceSkipNotTokenGuard proves the #10422
// review fix: the skip signal follows the fence decision the statement
// returns, never the affected-row count. A token-guard no-op (fence open,
// nothing written) must not report a fence skip it never took.
func TestRecordScopePassStateSignalsFenceSkipNotTokenGuard(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		fenced   bool
		recorded int64
		wantSkip bool
	}{
		{"fence holds, nothing written", true, 0, true},
		{"token guard no-op, fence open", false, 0, false},
		{"fence open, row written", false, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inserts := &testutil.FakeExecer{}
			beginner := newFakeImpactBeginner(inserts)
			beginner.state.passStateFenced = tc.fenced
			beginner.state.passStateRecorded = tc.recorded
			write := retractTestWrite()
			write.PartialEvidence = true
			write.PartialCauses = []string{"evidence_budget"}

			outcome, err := writer.RunSupplyChainImpactTx(context.Background(), beginner, write, nil, nil, nil, writer.ProtectedScanImpactPublicationSet{}, false, now)
			if err != nil {
				t.Fatalf("runSupplyChainImpactTx() error = %v", err)
			}
			if got := outcome.PassStateSkipped; got != tc.wantSkip {
				t.Fatalf("passStateSkipped = %v, want %v (fenced=%v recorded=%d)", got, tc.wantSkip, tc.fenced, tc.recorded)
			}
		})
	}
}

func findExecCallByQuery(calls []testutil.ExecCall, query string) *testutil.ExecCall {
	for i := range calls {
		if calls[i].Query == query {
			return &calls[i]
		}
	}
	return nil
}
