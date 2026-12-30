// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// chunkBatchFakeRows is a canned db.Rows over an identifier list.
type chunkBatchFakeRows struct {
	idents [][5]string
	pos    int
}

func (r *chunkBatchFakeRows) Next() bool { return r.pos < len(r.idents) }

func (r *chunkBatchFakeRows) Scan(dest ...any) error {
	if r.pos >= len(r.idents) {
		return fmt.Errorf("scan past end of chunk batch fake rows")
	}
	if len(dest) != 5 {
		return fmt.Errorf("chunk batch fake rows scan wants 5 destinations, got %d", len(dest))
	}
	for i := 0; i < 5; i++ {
		ptr, ok := dest[i].(*string)
		if !ok {
			return fmt.Errorf("chunk batch fake rows scan destination %d is not *string", i)
		}
		*ptr = r.idents[r.pos][i]
	}
	r.pos++
	return nil
}

func (r *chunkBatchFakeRows) Err() error { return nil }

func (r *chunkBatchFakeRows) Close() error { return nil }

type chunkBatchFakeBoolRows struct {
	val   bool
	empty bool
	done  bool
}

func (r *chunkBatchFakeBoolRows) Next() bool {
	if r.empty || r.done {
		return false
	}
	r.done = true
	return true
}

func (r *chunkBatchFakeBoolRows) Scan(dest ...any) error {
	ptr, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("bool fake rows scan destination is not *bool")
	}
	*ptr = r.val
	return nil
}

func (r *chunkBatchFakeBoolRows) Err() error   { return nil }
func (r *chunkBatchFakeBoolRows) Close() error { return nil }

type chunkBatchFakeInt64Rows struct {
	val  int64
	done bool
}

func (r *chunkBatchFakeInt64Rows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *chunkBatchFakeInt64Rows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("int64 fake rows scan wants 1 destination, got %d", len(dest))
	}
	ptr, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("int64 fake rows scan destination is not *int64")
	}
	*ptr = r.val
	return nil
}

func (r *chunkBatchFakeInt64Rows) Err() error   { return nil }
func (r *chunkBatchFakeInt64Rows) Close() error { return nil }

// chunkBatchFakeTx records every Exec and serves one canned identifier list
// for the chunk's SELECT. It proves the tick's statement shape without a
// database: the capacity lane (#10839) bounds on per-tick round trips.
type chunkBatchFakeTx struct {
	idents              [][5]string
	execs               []string
	args                [][]any
	knownExploitedReady bool
	// markerStates maps marker_name -> (completed_at IS NOT NULL) when non-nil;
	// a marker absent from markerStates returns zero rows (fresh install).
	markerStates   map[string]bool
	markerQueryErr error
	// probeScanned scripts RowsAffected for successive narrow-probe INSERTs,
	// oldest-first: the budgeted admission loop meters the scanned-copies
	// budget from these counts. Empty (the default) reads 0, so admission
	// never trips the budget on these fakes.
	probeScanned []int64
	stagedCount  int
	maxStaged    int
	identCursor  int
	probes       int
	queryCalls   int
	onQuery      func(string, []any)
}

func (f *chunkBatchFakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queryCalls++
	if f.queryCalls > 20000 {
		return nil, errors.New("chunkBatchFakeTx: query call limit exceeded")
	}
	if f.onQuery != nil {
		f.onQuery(query, args)
	}
	if query == countWinnersFirstIdentCopiesSQL {
		// Count-first escape (#11442): the first identifier's copy count is
		// its scripted probe volume, never a false zero when populated.
		var n int64
		if len(f.probeScanned) > 0 {
			n = f.probeScanned[0]
		}
		return &chunkBatchFakeInt64Rows{val: n}, nil
	}
	if strings.Contains(query, "supply_chain_impact_finding_supports_backfill") {
		if f.markerQueryErr != nil {
			return nil, f.markerQueryErr
		}
		if f.markerStates != nil {
			if len(args) == 1 {
				if name, ok := args[0].(string); ok {
					ready, present := f.markerStates[name]
					if !present {
						return &chunkBatchFakeBoolRows{empty: true}, nil
					}
					return &chunkBatchFakeBoolRows{val: ready}, nil
				}
			}
			return &chunkBatchFakeBoolRows{empty: true}, nil
		}
		if len(args) == 1 && args[0] == pgshared.SupplyChainImpactKnownExploitedFillMarker {
			return &chunkBatchFakeBoolRows{val: f.knownExploitedReady}, nil
		}
		return &chunkBatchFakeBoolRows{empty: true}, nil
	}
	return &chunkBatchFakeRows{idents: f.idents}, nil
}

func (f *chunkBatchFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	f.args = append(f.args, args)
	if strings.HasPrefix(strings.TrimSpace(query), insertWinnersKeyedBatchIdentPrefix) {
		f.stagedCount = len(args) / 5
		if f.stagedCount > f.maxStaged {
			f.maxStaged = f.stagedCount
		}
		return fakeChunkBatchResult{}, nil
	}
	if isChunkNarrowProbeInsert(query) {
		count := f.stagedCount
		if count <= 0 {
			count = 1
		}
		var n int64
		for k := 0; k < count; k++ {
			if f.identCursor < len(f.probeScanned) {
				n += f.probeScanned[f.identCursor]
			}
			f.identCursor++
		}
		f.probes++
		return fakeChunkBatchRowsAffected{n: n}, nil
	}
	return fakeChunkBatchResult{}, nil
}

// isChunkNarrowProbeInsert reports whether query appends one identifier's
// copies to a narrow table (as opposed to writing the chunk or staging
// tables): only those INSERTs carry a scanned-copy count. Both the shipped
// and the TOP-1 narrow tables count: the redefined budget meters index
// tuples on either path.
func isChunkNarrowProbeInsert(query string) bool {
	trimmed := strings.TrimSpace(query)
	return strings.HasPrefix(strings.ToUpper(trimmed), "INSERT") &&
		(strings.Contains(query, winnersKeyedNarrowTable) || strings.Contains(query, winnersKeyedTop1NarrowTable))
}

func (f *chunkBatchFakeTx) Commit() error   { return nil }
func (f *chunkBatchFakeTx) Rollback() error { return nil }

type fakeChunkBatchResult struct{}

func (fakeChunkBatchResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeChunkBatchResult) RowsAffected() (int64, error) { return 0, nil }

// fakeChunkBatchRowsAffected is the sql.Result of a scripted narrow-probe
// INSERT: RowsAffected is that identifier's canned scanned-copy count.
type fakeChunkBatchRowsAffected struct{ n int64 }

func (r fakeChunkBatchRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r fakeChunkBatchRowsAffected) RowsAffected() (int64, error) { return r.n, nil }

// chunkBatchIdents builds n distinct canned identifiers.
func chunkBatchIdents(n int) [][5]string {
	out := make([][5]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, [5]string{
			fmt.Sprintf("pkg-%d", i),
			fmt.Sprintf("repo-%d", i),
			fmt.Sprintf("digest-%d", i),
			fmt.Sprintf("c0-%d", i),
			fmt.Sprintf("adv-%d", i),
		})
	}
	return out
}

// insertExecs counts the Exec calls that insert chunk identifiers.
func insertExecs(f *chunkBatchFakeTx) int {
	n := 0
	for _, q := range f.execs {
		trimmed := strings.TrimSpace(q)
		if strings.HasPrefix(strings.ToUpper(trimmed), "INSERT") && strings.Contains(q, "winners_keyed_chunk_idents") {
			n++
		}
	}
	return n
}

// TestBuildWinnersKeyedChunkBatchesIdentifierInserts is the #10839 theory
// shim in test form: a saturated 200-identifier tick must pack the whole
// chunk into one INSERT statement, not one round trip per identifier. The
// per-tick round-trip count is the capacity term this lane removes; the
// chunk bound, order, and truncate rule are unchanged.
func TestBuildWinnersKeyedChunkBatchesIdentifierInserts(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(201)}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 10000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 200 {
		t.Fatalf("identifiers = %d, want 200", outcome.Identifiers)
	}
	if !outcome.Truncated {
		t.Fatalf("truncated = false, want true for a 201-row identifier set against a 200 bound")
	}
	if got := insertExecs(fake); got != 1 {
		t.Fatalf("identifier INSERT statements = %d, want 1 batched statement", got)
	}
	// The chunk INSERT carries every admitted identifier in oldest-first
	// order. The budgeted admission stages identifiers one at a time beside
	// it (one staging row per probe), so only the chunk-table INSERT's args
	// are read here.
	var gotIDs [][5]string
	for k, q := range fake.execs {
		trimmed := strings.TrimSpace(q)
		if !strings.HasPrefix(strings.ToUpper(trimmed), "INSERT") || !strings.Contains(q, "winners_keyed_chunk_idents") {
			continue
		}
		argSet := fake.args[k]
		for i := 0; i+5 <= len(argSet); i += 5 {
			var id [5]string
			for j := 0; j < 5; j++ {
				s, ok := argSet[i+j].(string)
				if !ok {
					t.Fatalf("batched arg %d is %T, want string", i+j, argSet[i+j])
				}
				id[j] = s
			}
			gotIDs = append(gotIDs, id)
		}
	}
	if len(gotIDs) != 200 {
		t.Fatalf("batched identifiers = %d, want 200", len(gotIDs))
	}
	for i := range gotIDs {
		if gotIDs[i] != fake.idents[i] {
			t.Fatalf("batched identifier %d = %v, want %v (oldest-first order)", i, gotIDs[i], fake.idents[i])
		}
	}
}

// TestBuildWinnersKeyedChunkSingleIdentifierCompletes keeps the hot-partition
// rule: one identifier still drains in one INSERT, never zero.
func TestBuildWinnersKeyedChunkSingleIdentifierCompletes(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(1)}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 1, ScannedCopies: 10000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 1 || outcome.Truncated {
		t.Fatalf("outcome = %+v, want {Identifiers:1 truncated:false}", outcome)
	}
	if got := insertExecs(fake); got != 1 {
		t.Fatalf("identifier INSERT statements = %d, want 1", got)
	}
}

// TestBuildWinnersKeyedChunkEmptyInsertsNothing keeps the empty-window rule:
// no identifier INSERT runs when the set is empty.
func TestBuildWinnersKeyedChunkEmptyInsertsNothing(t *testing.T) {
	fake := &chunkBatchFakeTx{}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 10000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 0 || outcome.Truncated {
		t.Fatalf("outcome = %+v, want {Identifiers:0 truncated:false}", outcome)
	}
	if got := insertExecs(fake); got != 0 {
		t.Fatalf("identifier INSERT statements = %d, want 0", got)
	}
}

// TestBuildWinnersKeyedChunkBatchClampAboveParameterCeiling is the #11157
// failing-first test: a chunk above the Postgres parameter ceiling (65,535
// params at 5 per row = 13,107 rows) must fail closed with an explicit bound
// error instead of sending an over-limit INSERT to the server.
func TestBuildWinnersKeyedChunkBatchClampAboveParameterCeiling(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(13109)}
	_, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 50000, Identifiers: 13108, ScannedCopies: 10000})
	if err == nil {
		t.Fatalf("buildWinnersKeyedChunk with 13108 Identifiers: got nil error, want parameter-ceiling clamp")
	}
	if got := insertExecs(fake); got != 0 {
		t.Fatalf("identifier INSERT statements = %d, want 0 (clamp before Exec)", got)
	}
}

// TestWinnersChunkDefaults pins the keyed winners chunk bounds (eshu-hq/eshu#10839,
// Dec 6(ii)). The identifier bound stays 200: a 1000 bound was tried on QA and
// rolled back (the first tick took 710.8 s for 237,063 kept rows, 1.8x the
// per-kept-row cost of the 200 bound). The scanned-copies budget defaults to
// 10,000 pre-filter copies (Dec 5(a) unit cost over the 15 s bar). The
// zero-value store must resolve all three defaults, the default batch stays
// one INSERT far under the Postgres parameter ceiling (200 x 5 = 1000 params
// vs the 13107-row clamp), and a saturated default-bound tick admits exactly
// the bound in one statement with truncation (oldest-first order is pinned
// element-wise by TestBuildWinnersKeyedChunkBatchesIdentifierInserts).
func TestWinnersChunkDefaults(t *testing.T) {
	var empty SupplyChainImpactWinnersStore
	if got := empty.chunkBounds(); got.Identifiers != 200 || got.DirtyRows != 5000 || got.ScannedCopies != 10000 {
		t.Fatalf("default chunkBounds() = %+v, want {DirtyRows:5000 Identifiers:200 ScannedCopies:10000}", got)
	}
	if params := empty.chunkBounds().Identifiers * 5; params > 65535 || empty.chunkBounds().Identifiers > int64(maxWinnersKeyedChunkBatchIdents) {
		t.Fatalf("default batch is 1000 params at 200 identifiers, want under the 65535 parameter ceiling and the %d-row clamp", maxWinnersKeyedChunkBatchIdents)
	}
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(201)}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, empty.chunkBounds())
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk at the default bound: %v", err)
	}
	if outcome.Identifiers != 200 || !outcome.Truncated {
		t.Fatalf("outcome = %+v, want {Identifiers:200 truncated:true}", outcome)
	}
	if got := insertExecs(fake); got != 1 {
		t.Fatalf("identifier INSERT statements = %d, want 1 batched statement", got)
	}
}

// TestBuildWinnersKeyedChunkBatchExactCeilingSucceeds pins the clamp boundary:
// exactly maxWinnersKeyedChunkBatchIdents (13,107 = 65,535/5) identifiers must
// still build one INSERT (the clamp fires strictly above the ceiling).
func TestBuildWinnersKeyedChunkBatchExactCeilingSucceeds(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(13107)}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 50000, Identifiers: 13107, ScannedCopies: 10000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk with 13107 Identifiers: %v, want success at the exact ceiling", err)
	}
	if outcome.Identifiers != 13107 {
		t.Fatalf("identifiers = %d, want 13107", outcome.Identifiers)
	}
	if got := insertExecs(fake); got != 1 {
		t.Fatalf("identifier INSERT statements = %d, want 1", got)
	}
}

// TestBuildWinnersKeyedChunkScannedBudgetTruncates is the Dec 6(ii) unit
// proof: with 5 identifiers at 250 scanned copies each and a 1000-copy
// budget, admission stops before the fifth (250, 500, 750, 1000 admitted,
// then 1000 >= 1000 trips the check), the chunk carries exactly the
// admitted oldest-first prefix in one INSERT, and the outcome names the
// budget. The accumulation lands exactly on the budget, so the test also
// pins the boundary: a spent budget stops admission (> would admit the
// fifth).
func TestBuildWinnersKeyedChunkScannedBudgetTruncates(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(5), probeScanned: []int64{250, 250, 250, 250, 250}}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 1000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 4 {
		t.Fatalf("identifiers = %d, want 4 (budget 1000 at 250 scanned each, boundary-exact)", outcome.Identifiers)
	}
	if outcome.Truncated || !outcome.budgetTruncated {
		t.Fatalf("outcome = %+v, want {truncated:false budgetTruncated:true} (budget-only trip)", outcome)
	}
	if got := insertExecs(fake); got != 1 {
		t.Fatalf("identifier INSERT statements = %d, want 1 batched statement", got)
	}
	if got := winnersChunkTruncatedBy(outcome); got != supplychaincore.WinnersChunkTruncatedByScannedCopies {
		t.Fatalf("truncated by = %q, want %q", got, supplychaincore.WinnersChunkTruncatedByScannedCopies)
	}
}

// TestBuildWinnersKeyedChunkFirstIdentifierCompletesOverBudget pins the
// hot-identifier rule in the over-budget-within-2x-escape band: at budget
// 200 the first identifier's 240 copies pass the budget but not the
// #11442 escape threshold (400), so it still completes whole (never
// split, never stalled) and the tick reports truncation while queued.
func TestBuildWinnersKeyedChunkFirstIdentifierCompletesOverBudget(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(2), probeScanned: []int64{240, 240}}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 200})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 1 {
		t.Fatalf("identifiers = %d, want exactly the first (always admitted, never split)", outcome.Identifiers)
	}
	if outcome.Truncated || !outcome.budgetTruncated {
		t.Fatalf("outcome = %+v, want {truncated:false budgetTruncated:true} (budget-only trip)", outcome)
	}
}

// TestBuildWinnersKeyedChunkFirstIdentifierEscapesOverTwiceBudget is the
// companion past the escape threshold: 240 > 2*100, so the count-first
// escape admits nothing, runs no probe, and names scanned_volume.
func TestBuildWinnersKeyedChunkFirstIdentifierEscapesOverTwiceBudget(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(2), probeScanned: []int64{240, 240}}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 100})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if !outcome.scannedVolumeEscape || outcome.Identifiers != 0 || outcome.hotCopies != 240 {
		t.Fatalf("outcome = %+v, want scannedVolumeEscape with 0 admitted and hotCopies 240", outcome)
	}
	if fake.probes != 0 || insertExecs(fake) != 0 {
		t.Fatalf("escape probed/inserted: probes=%d inserts=%d, want 0/0", fake.probes, insertExecs(fake))
	}
	if got := winnersChunkTruncatedBy(outcome); got != supplychaincore.WinnersChunkTruncatedByScannedVolume {
		t.Fatalf("truncated by = %q, want %q", got, supplychaincore.WinnersChunkTruncatedByScannedVolume)
	}
}

// TestBuildWinnersKeyedChunkBothBoundsTruncate pins the both-bounds outcome:
// an identifier set past the identifier bound whose budgeted prefix then
// spends the scanned-copies budget reports both.
func TestBuildWinnersKeyedChunkBothBoundsTruncate(t *testing.T) {
	fake := &chunkBatchFakeTx{idents: chunkBatchIdents(205), probeScanned: []int64{300, 300, 300, 300}}
	outcome, err := buildWinnersKeyedChunk(context.Background(), fake, winnersChunkBounds{DirtyRows: 5000, Identifiers: 200, ScannedCopies: 1000})
	if err != nil {
		t.Fatalf("buildWinnersKeyedChunk: %v", err)
	}
	if outcome.Identifiers != 4 {
		t.Fatalf("identifiers = %d, want 4 (budget trips inside the 200-identifier prefix)", outcome.Identifiers)
	}
	if !outcome.Truncated || !outcome.budgetTruncated {
		t.Fatalf("outcome = %+v, want {truncated:true budgetTruncated:true}", outcome)
	}
	if got := winnersChunkTruncatedBy(outcome); got != supplychaincore.WinnersChunkTruncatedByBoth {
		t.Fatalf("truncated by = %q, want %q", got, supplychaincore.WinnersChunkTruncatedByBoth)
	}
}

// TestWinnersChunkTruncatedByReason pins the truncation-reason mapping: the
// log distinguishes a budget trip from an identifier-bound trip, and a
// drained tick reports neither. truncated keeps its identifier-bound meaning
// (the builder sets it only for the identifier bound), so the pair reads
// unambiguously.
func TestWinnersChunkTruncatedByReason(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome winnersChunkOutcome
		want    string
	}{
		{"drained", winnersChunkOutcome{Identifiers: 3}, ""},
		{"identifiers", winnersChunkOutcome{Identifiers: 200, Truncated: true}, supplychaincore.WinnersChunkTruncatedByIdentifiers},
		{"scanned copies", winnersChunkOutcome{Identifiers: 4, budgetTruncated: true}, supplychaincore.WinnersChunkTruncatedByScannedCopies},
		{"both", winnersChunkOutcome{Identifiers: 4, Truncated: true, budgetTruncated: true}, supplychaincore.WinnersChunkTruncatedByBoth},
		{"scanned volume", winnersChunkOutcome{scannedVolumeEscape: true, Truncated: true, budgetTruncated: true}, supplychaincore.WinnersChunkTruncatedByScannedVolume},
	} {
		if got := winnersChunkTruncatedBy(tc.outcome); got != tc.want {
			t.Errorf("%s: truncated by = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestWinnersChunkTop1BudgetAndSingleIdentProbing pins the #11867 TOP-1 budget
// (40,000 index tuples when marker-complete, 10,000 when marker-absent,
// explicit override honored on both) and proves both variants keep strictly
// one-identifier-at-a-time probing so skewed [sparse, dense...] queues never
// burst multiple heavy identifiers past the scanned-copies budget (#11442).
func TestWinnersChunkTop1BudgetAndSingleIdentProbing(t *testing.T) {
	var def SupplyChainImpactWinnersStore
	bounds := def.chunkBounds()
	if bounds.ScannedCopies != 10000 || bounds.scannedCopiesTop1 != 40000 {
		t.Fatalf("default scanned bounds = fallback:%d top1:%d, want 10000/40000", bounds.ScannedCopies, bounds.scannedCopiesTop1)
	}
	explicit := SupplyChainImpactWinnersStore{ChunkMaxScannedCopies: 2400}.chunkBounds()
	if resolveWinnersChunkScannedBudget(explicit, false) != 2400 || resolveWinnersChunkScannedBudget(explicit, true) != 2400 {
		t.Fatalf("explicit override not honored on both variants: %+v", explicit)
	}
	scanned56 := make([]int64, 56)
	for i := range scanned56 {
		scanned56[i] = 225
	}
	// Fallback (marker not ready) stops at 45 idents (10k budget) with 45 single-ident probes.
	fb := &chunkBatchFakeTx{idents: chunkBatchIdents(56), probeScanned: scanned56, knownExploitedReady: false}
	fbOut, err := buildWinnersKeyedChunk(context.Background(), fb, bounds)
	if err != nil {
		t.Fatalf("fallback buildWinnersKeyedChunk: %v", err)
	}
	if fbOut.KeyPresenceProbe || fbOut.Identifiers != 45 || !fbOut.budgetTruncated || fb.probes != 45 || fb.maxStaged != 1 {
		t.Fatalf("fallback outcome=%+v probes=%d maxStaged=%d, want keyPresence=false idents=45 budgetTruncated=true probes=45 maxStaged=1", fbOut, fb.probes, fb.maxStaged)
	}
	// TOP-1 (known_exploited fill marker ready, retired key_presence marker absent) drains all 56 idents under 40k budget strictly 1-by-1.
	top1 := &chunkBatchFakeTx{idents: chunkBatchIdents(56), probeScanned: scanned56, knownExploitedReady: true}
	top1Out, err := buildWinnersKeyedChunk(context.Background(), top1, bounds)
	if err != nil {
		t.Fatalf("top1 buildWinnersKeyedChunk: %v", err)
	}
	if !top1Out.KeyPresenceProbe || top1Out.Identifiers != 56 || top1Out.budgetTruncated || top1.probes != 56 || top1.maxStaged != 1 {
		t.Fatalf("top1 outcome=%+v probes=%d maxStaged=%d, want keyPresence=true idents=56 budgetTruncated=false probes=56 maxStaged=1", top1Out, top1.probes, top1.maxStaged)
	}
	// Skewed queue ([1, 15000, 15000, ...]): sparse index 0 must never trigger
	// multi-ident burst; admission stops at 4 idents (45,001 >= 40,000), never 17.
	skewed := make([]int64, 17)
	skewed[0] = 1
	for i := 1; i < len(skewed); i++ {
		skewed[i] = 15000
	}
	skew := &chunkBatchFakeTx{idents: chunkBatchIdents(len(skewed)), probeScanned: skewed, knownExploitedReady: true}
	skewOut, err := buildWinnersKeyedChunk(context.Background(), skew, bounds)
	if err != nil {
		t.Fatalf("skewed buildWinnersKeyedChunk: %v", err)
	}
	if skewOut.Identifiers != 4 || !skewOut.budgetTruncated || skew.probes != 4 || skew.maxStaged != 1 {
		t.Fatalf("skewed outcome=%+v probes=%d maxStaged=%d, want idents=4 budgetTruncated=true probes=4 maxStaged=1", skewOut, skew.probes, skew.maxStaged)
	}
	// Explicit TOP-1 override (5,000) on skewed [1, 15000, 15000] stops at 2 idents (15,001 >= 5,000).
	tightBounds := SupplyChainImpactWinnersStore{ChunkMaxScannedCopies: 5000}.chunkBounds()
	tight := &chunkBatchFakeTx{idents: chunkBatchIdents(3), probeScanned: []int64{1, 15000, 15000}, knownExploitedReady: true}
	tightOut, err := buildWinnersKeyedChunk(context.Background(), tight, tightBounds)
	if err != nil {
		t.Fatalf("tight skewed buildWinnersKeyedChunk: %v", err)
	}
	if tightOut.Identifiers != 2 || !tightOut.budgetTruncated || tight.probes != 2 || tight.maxStaged != 1 {
		t.Fatalf("tight skewed outcome=%+v probes=%d maxStaged=%d, want idents=2 budgetTruncated=true probes=2 maxStaged=1", tightOut, tight.probes, tight.maxStaged)
	}
}

// TestWinnersChunkTop1GatedSolelyOnKnownExploitedMarker pins the #12921 Wave 4
// TOP-1 probe gate: TOP-1 dropped key_presence guards in #11691 and #13021
// retired the key-presence fill, so supply_chain_impact_known_exploited_fill_v1
// (#12366) is the sole TOP-1 gate. On a fresh install where
// supply_chain_impact_key_presence_fill_v1 is absent, a complete
// known_exploited marker selects TOP-1; an absent/incomplete known_exploited
// marker (even if key_presence_fill_v1 is complete) or a marker query error
// fails closed to the legacy probe.
func TestWinnersChunkTop1GatedSolelyOnKnownExploitedMarker(t *testing.T) {
	t.Parallel()
	var def SupplyChainImpactWinnersStore
	bounds := def.chunkBounds()

	hasExec := func(execs []string, want string) bool {
		for _, q := range execs {
			if q == want {
				return true
			}
		}
		return false
	}

	for _, tc := range []struct {
		name      string
		fake      *chunkBatchFakeTx
		wantTop1  bool
		wantProbe string
		denyProbe string
	}{
		{
			name: "fresh install: known_exploited complete, key_presence absent",
			fake: &chunkBatchFakeTx{
				idents:       chunkBatchIdents(2),
				markerStates: map[string]bool{pgshared.SupplyChainImpactKnownExploitedFillMarker: true},
			},
			wantTop1:  true,
			wantProbe: insertWinnersKeyedTop1NarrowBatchSQL,
			denyProbe: insertWinnersKeyedNarrowBatchSQL,
		},
		{
			name: "known_exploited absent even when key_presence complete",
			fake: &chunkBatchFakeTx{
				idents:       chunkBatchIdents(2),
				markerStates: map[string]bool{evidence.SupplyChainImpactKeyPresenceFillMarker: true},
			},
			wantTop1:  false,
			wantProbe: insertWinnersKeyedNarrowBatchSQL,
			denyProbe: insertWinnersKeyedTop1NarrowBatchSQL,
		},
		{
			name: "known_exploited incomplete even when key_presence complete",
			fake: &chunkBatchFakeTx{
				idents: chunkBatchIdents(2),
				markerStates: map[string]bool{
					evidence.SupplyChainImpactKeyPresenceFillMarker:    true,
					pgshared.SupplyChainImpactKnownExploitedFillMarker: false,
				},
			},
			wantTop1:  false,
			wantProbe: insertWinnersKeyedNarrowBatchSQL,
			denyProbe: insertWinnersKeyedTop1NarrowBatchSQL,
		},
		{
			name: "both markers absent",
			fake: &chunkBatchFakeTx{
				idents:       chunkBatchIdents(2),
				markerStates: map[string]bool{},
			},
			wantTop1:  false,
			wantProbe: insertWinnersKeyedNarrowBatchSQL,
			denyProbe: insertWinnersKeyedTop1NarrowBatchSQL,
		},
		{
			name: "marker query error fails closed",
			fake: &chunkBatchFakeTx{
				idents:         chunkBatchIdents(2),
				markerQueryErr: errors.New("simulated marker read failure"),
			},
			wantTop1:  false,
			wantProbe: insertWinnersKeyedNarrowBatchSQL,
			denyProbe: insertWinnersKeyedTop1NarrowBatchSQL,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWinnersKeyedChunk(context.Background(), tc.fake, bounds)
			if err != nil {
				t.Fatalf("buildWinnersKeyedChunk: %v", err)
			}
			if out.KeyPresenceProbe != tc.wantTop1 {
				t.Fatalf("keyPresenceProbe = %v, want %v", out.KeyPresenceProbe, tc.wantTop1)
			}
			if !hasExec(tc.fake.execs, tc.wantProbe) {
				t.Errorf("expected probe SQL not executed")
			}
			if hasExec(tc.fake.execs, tc.denyProbe) {
				t.Errorf("unexpected probe SQL executed")
			}
		})
	}
}
