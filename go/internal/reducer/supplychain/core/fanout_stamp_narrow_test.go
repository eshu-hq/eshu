// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// The #11974 shape-2 ruling, no database: a freshly row-read holder is
// stamped with the union of the 5-id read chunks that returned it, not the
// fan-out's global stamp union. Chunk reads cover every lookup id, so the
// chunk union is a superset of the holder's held changed ids; the reopen
// merge never narrows a stored stamp, so a narrower incoming stamp cannot
// lose ids. Holders without chunk evidence (continuation list, in-flight
// adds) keep the full stamp, and the queued-holder prefilter still reads
// the full union.

// chunkHolderFanOut is a fan-out port whose holder read answers per lookup
// id (byID) instead of returning every holder for every chunk, and whose
// reopen keeps one stamp per holder the way the Postgres merge does: a
// pending holder whose stored stamp covers the incoming stamp is a
// pending_noop, otherwise the stamps union (never narrow) as
// stamp_widened. A holder that is not pending reopens and becomes pending
// with the incoming stamp.
type chunkHolderFanOut struct {
	*stubFanOut
	byID     map[string][]string
	stored   map[string][]string
	pending  map[string]bool
	outcomes map[string]FanOutOutcome
}

func newChunkHolderFanOut(byID map[string][]string) *chunkHolderFanOut {
	return &chunkHolderFanOut{
		stubFanOut: &stubFanOut{payload: map[string]any{}},
		byID:       byID,
		stored:     map[string][]string{},
		pending:    map[string]bool{},
		outcomes:   map[string]FanOutOutcome{},
	}
}

func (s *chunkHolderFanOut) FindHolderScopes(_ context.Context, ownScopeID string, lookupIDs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, "rows")
	s.findOwn = append(s.findOwn, ownScopeID)
	s.findCalls = append(s.findCalls, append([]string(nil), lookupIDs...))
	if s.findErr != nil {
		return nil, s.findErr
	}
	seen := map[string]struct{}{}
	var out []string
	for _, id := range lookupIDs {
		for _, holder := range s.byID[id] {
			if _, dup := seen[holder]; dup {
				continue
			}
			seen[holder] = struct{}{}
			out = append(out, holder)
		}
	}
	sort.Strings(out)
	return out, nil
}

// stampCovers mirrors the reopen cover rule: a stored stamp covers an
// incoming one when it names every incoming id; the sentinel covers
// everything and is covered only by itself.
func stampCovers(stored, incoming []string) bool {
	if evidence.FanOutStampSentinelExported(incoming) {
		return evidence.FanOutStampSentinelExported(stored)
	}
	if evidence.FanOutStampSentinelExported(stored) {
		return true
	}
	set := make(map[string]struct{}, len(stored))
	for _, id := range stored {
		set[id] = struct{}{}
	}
	for _, id := range incoming {
		if _, ok := set[id]; !ok {
			return false
		}
	}
	return true
}

func (s *chunkHolderFanOut) ReopenHolderDetailed(_ context.Context, holder string, origin FanOutOrigin) (FanOutReopen, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reopened = append(s.reopened, holder)
	s.origins = append(s.origins, origin)
	outcome := FanOutReopened
	switch {
	case s.pending[holder] && stampCovers(s.stored[holder], origin.CVEIDs):
		outcome = FanOutPendingNoop
	case s.pending[holder]:
		s.stored[holder] = CapFanOutStampCVEIDs(finding.UnionSortedStrings(s.stored[holder], origin.CVEIDs))
		outcome = FanOutStampWidened
	default:
		s.stored[holder] = append([]string(nil), origin.CVEIDs...)
		s.pending[holder] = true
	}
	s.outcomes[holder] = outcome
	return FanOutReopen{Outcome: outcome}, nil
}

// narrowIDs builds n sorted CVE ids starting at base: CVE-2026-<base>...
func narrowIDs(base, n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("CVE-2026-%04d", base+i))
	}
	return out
}

func runFanOutDirect(t *testing.T, port SupplyChainImpactFanOut, intent reducercontract.Intent, write SupplyChainImpactWriteResult) fanout.FanOutResult {
	t.Helper()
	handler := fanOutHandler(port, &changeWriter{}, nil)
	result, err := handler.fanOutHolders(context.Background(), intent, write, fanout.FanOutCauseAdvisory, fanout.InFlightAtLoadEnd{})
	if err != nil {
		t.Fatalf("fanOutHolders() error = %v", err)
	}
	return result
}

func originByHolder(port *chunkHolderFanOut) map[string][]string {
	out := make(map[string][]string, len(port.reopened))
	for i, holder := range port.reopened {
		out[holder] = port.origins[i].CVEIDs
	}
	return out
}

// TestFanOutNarrowsStampPerHolderToChunkUnion is the theory test: a holder
// of 1 of 12 lookup ids is stamped with its chunk only, a holder returned
// by two chunks unions both, the prefilter still reads the full union, and
// the holder reads partition the lookup ids exactly once (no new reads).
func TestFanOutNarrowsStampPerHolderToChunkUnion(t *testing.T) {
	t.Parallel()

	ids := narrowIDs(1001, 12) // chunks [1001-1005] [1006-1010] [1011-1012]
	port := newChunkHolderFanOut(map[string][]string{
		"CVE-2026-1007": {"holder-a"},
		"CVE-2026-1002": {"holder-b"},
		"CVE-2026-1011": {"holder-b"},
	})
	result := runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: ids})

	origins := originByHolder(port)
	if want := ids[5:10]; !slices.Equal(origins["holder-a"], want) {
		t.Fatalf("holder-a stamp = %v, want its chunk union %v", origins["holder-a"], want)
	}
	wantB := append(append([]string{}, ids[0:5]...), ids[10:12]...)
	if !slices.Equal(origins["holder-b"], wantB) {
		t.Fatalf("holder-b stamp = %v, want union of its two chunks %v", origins["holder-b"], wantB)
	}
	if len(port.queuedStampOuts) != 1 || !slices.Equal(port.queuedStampOuts[0], ids) {
		t.Fatalf("prefilter stampOut = %v, want the full union %v", port.queuedStampOuts, ids)
	}
	var readIDs []string
	for _, call := range port.findCalls {
		readIDs = append(readIDs, call...)
	}
	sort.Strings(readIDs)
	if !slices.Equal(readIDs, ids) {
		t.Fatalf("holder-read ids = %v, want each lookup id read exactly once %v", readIDs, ids)
	}
	subs := map[string]float64{}
	result.MergeSubSignals(subs)
	if got := subs["fanout_stamp_narrowed"]; got != 2 {
		t.Fatalf("fanout_stamp_narrowed sub-signal = %v, want 2 narrowed holders", got)
	}
}

// TestSecondFanOutAddingUnrelatedIDIsPendingNoopNotStampWidened is the
// end-to-end effect: after a narrowed stamp, a second fan-out that adds
// one unrelated id the holder does not hold leaves its queued stamp alone
// (pending_noop) instead of widening it with the global union.
func TestSecondFanOutAddingUnrelatedIDIsPendingNoopNotStampWidened(t *testing.T) {
	t.Parallel()

	first := narrowIDs(1001, 5)
	port := newChunkHolderFanOut(map[string][]string{"CVE-2026-1003": {"holder-a"}})
	runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: first})
	if !slices.Equal(port.stored["holder-a"], first) {
		t.Fatalf("stored stamp after first fan-out = %v, want the chunk %v", port.stored["holder-a"], first)
	}

	second := append(append([]string{}, first...), "CVE-2026-1006")
	result := runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: second})
	if got := port.outcomes["holder-a"]; got != FanOutPendingNoop {
		t.Fatalf("second fan-out outcome = %v, want %v", got, FanOutPendingNoop)
	}
	if !slices.Equal(port.stored["holder-a"], first) {
		t.Fatalf("stored stamp after second fan-out = %v, want unchanged %v", port.stored["holder-a"], first)
	}
	if result.StampWidened != 0 || result.PendingNoop != 1 {
		t.Fatalf("result widened=%d noop=%d, want widened=0 noop=1", result.StampWidened, result.PendingNoop)
	}
}

// TestFanOutContinuationAndInFlightHoldersKeepFullStamp pins the no-evidence
// legs: a fanout_remaining continuation holder and in-flight adds (one also
// row-read, one with no rows at all) keep the full stampOut, because chunk
// evidence cannot prove what an in-flight pass is about to derive.
func TestFanOutContinuationAndInFlightHoldersKeepFullStamp(t *testing.T) {
	t.Parallel()

	ids := narrowIDs(1001, 12)
	port := newChunkHolderFanOut(map[string][]string{
		"CVE-2026-1001": {"holder-c"},
		"CVE-2026-1002": {"holder-d"},
	})
	port.inFlight = []string{"holder-d", "holder-e"}
	port.payload = map[string]any{
		PayloadKeyFanOutOwed:      true,
		PayloadKeyFanOutRemaining: []any{"holder-c"},
	}
	runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: ids})

	origins := originByHolder(port)
	for _, holder := range []string{"holder-c", "holder-d", "holder-e"} {
		if !slices.Equal(origins[holder], ids) {
			t.Fatalf("%s stamp = %v, want the full stamp %v", holder, origins[holder], ids)
		}
	}
}

// TestFanOutNarrowingCapBoundaries pins the cap interaction: over
// FanOutOriginCVEIDCap lookup ids, a holder of one chunk takes that chunk
// (bounded, not the sentinel), while a holder returned by every chunk
// still caps to the sentinel. The prefilter keeps the sentinel union.
func TestFanOutNarrowingCapBoundaries(t *testing.T) {
	t.Parallel()

	ids := narrowIDs(2000, FanOutOriginCVEIDCap+1)
	byID := map[string][]string{ids[0]: {"holder-one"}}
	for _, id := range ids {
		byID[id] = append(byID[id], "holder-all")
	}
	port := newChunkHolderFanOut(byID)
	runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: ids})

	origins := originByHolder(port)
	if want := ids[:fanout.FanOutHolderReadChunk]; !slices.Equal(origins["holder-one"], want) {
		t.Fatalf("holder-one stamp = %v, want its chunk %v", origins["holder-one"], want)
	}
	if !slices.Equal(origins["holder-all"], []string{FanOutStampSentinel}) {
		t.Fatalf("holder-all stamp = %v, want the sentinel over the cap", origins["holder-all"])
	}
	if len(port.queuedStampOuts) != 1 || !slices.Equal(port.queuedStampOuts[0], []string{FanOutStampSentinel}) {
		t.Fatalf("prefilter stampOut = %v, want the sentinel union", port.queuedStampOuts)
	}
}

// TestFanOutNarrowingCorruptStampAndScopedShape: a corrupt stamp on the
// committing intent parses as no set (fail-closed, unchanged), the
// narrowed holder still takes its chunk union, and the holder's next
// one-hop pass scopes exactly to it. Empty and sentinel stamps stay full.
func TestFanOutNarrowingCorruptStampAndScopedShape(t *testing.T) {
	t.Parallel()

	ids := narrowIDs(1001, 7)
	port := newChunkHolderFanOut(map[string][]string{"CVE-2026-1006": {"holder-a"}})
	port.payload = map[string]any{PayloadKeyFanOutOrigin: map[string]any{
		"scope_id": "scope:src", FanOutStampCVEKey: "not-a-list",
	}}
	runFanOutDirect(t, port, fanOutIntent(2, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: ids})

	origins := originByHolder(port)
	if want := ids[5:7]; !slices.Equal(origins["holder-a"], want) {
		t.Fatalf("holder-a stamp = %v, want its chunk union %v", origins["holder-a"], want)
	}
	next := fanOutIntent(1, scopedStampPayload(origins["holder-a"]...))
	if got := ScopedPassCVEIDs(next); !slices.Equal(got, ids[5:7]) {
		t.Fatalf("holder next pass scope = %v, want the narrowed stamp %v", got, ids[5:7])
	}
	if got := ScopedPassCVEIDs(fanOutIntent(1, scopedStampPayload())); got != nil {
		t.Fatalf("empty stamp scope = %v, want nil (full pass)", got)
	}
	if got := ScopedPassCVEIDs(fanOutIntent(1, scopedStampPayload(FanOutStampSentinel))); got != nil {
		t.Fatalf("sentinel stamp scope = %v, want nil (full pass)", got)
	}
}

// TestOneHopSuppressionFanOutNarrowsPerHolder pins the one-hop leg: only
// the suppression ids fan out, and a holder of one takes its chunk union,
// not the stamp that caused the one-hop pass and not the other chunks.
func TestOneHopSuppressionFanOutNarrowsPerHolder(t *testing.T) {
	t.Parallel()

	suppression := narrowIDs(3001, 7)
	port := newChunkHolderFanOut(map[string][]string{"CVE-2026-3006": {"holder-a"}})
	port.payload = scopedStampPayload("CVE-2026-9001")
	runFanOutDirect(t, port, fanOutIntent(1, port.payload),
		SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-3999"}, SuppressionCVEIDs: suppression})

	origins := originByHolder(port)
	if want := suppression[5:7]; !slices.Equal(origins["holder-a"], want) {
		t.Fatalf("holder-a stamp = %v, want its suppression chunk %v", origins["holder-a"], want)
	}
	var readIDs []string
	for _, call := range port.findCalls {
		readIDs = append(readIDs, call...)
	}
	sort.Strings(readIDs)
	if !slices.Equal(readIDs, suppression) {
		t.Fatalf("one-hop holder-read ids = %v, want only the suppression ids %v", readIDs, suppression)
	}
}

// TestNarrowedStampScopedAccuracyDifferential runs the holder's next pass
// over the two-CVE fixture with a chunk-shaped stamp (the held CVE plus
// unrelated chunk mates): scoped findings for the held CVE match the full
// pass exactly, and with out-of-stamp rows present the #10415 fallback
// still runs the pass full with full-pass findings.
func TestNarrowedStampScopedAccuracyDifferential(t *testing.T) {
	t.Parallel()

	scopeFacts, active := differentialFixture()
	full, _ := runDifferentialPass(t, scopeFacts, active, fallbackFixtureSeeds(), map[string]any{})
	if len(findingsForCVE(full, "CVE-2026-9001")) == 0 {
		t.Fatal("full pass derived no findings for CVE-2026-9001: the fixture proves nothing")
	}
	narrowed := scopedStampPayload("CVE-2026-9001", "CVE-2026-9101", "CVE-2026-9102", "CVE-2026-9103", "CVE-2026-9104")

	scopedWriter, _ := runFallbackPass(t, scopeFacts, active, fallbackFixtureSeeds(), false, nil, narrowed)
	wantScope := []string{"CVE-2026-9001", "CVE-2026-9101", "CVE-2026-9102", "CVE-2026-9103", "CVE-2026-9104"}
	if !reflect.DeepEqual(scopedWriter.write.ScopedCVEIDs, wantScope) {
		t.Fatalf("scoped write scope = %v, want the narrowed stamp %v", scopedWriter.write.ScopedCVEIDs, wantScope)
	}
	if got := findingsForCVE(scopedWriter.write.Findings, "CVE-2026-9001"); !reflect.DeepEqual(got, findingsForCVE(full, "CVE-2026-9001")) {
		t.Fatalf("narrowed scoped findings for the held CVE differ from the full pass:\nscoped=%+v\nfull=%+v", got, findingsForCVE(full, "CVE-2026-9001"))
	}

	fallbackWriter, _ := runFallbackPass(t, scopeFacts, active, fallbackFixtureSeeds(), true, nil, narrowed)
	if len(fallbackWriter.write.ScopedCVEIDs) != 0 {
		t.Fatalf("fallback write scope = %v, want full (empty) under the #10415 fallback", fallbackWriter.write.ScopedCVEIDs)
	}
	if !reflect.DeepEqual(fallbackWriter.write.Findings, full) {
		t.Fatalf("fallback findings differ from the full pass:\nfallback=%+v\nfull=%+v", fallbackWriter.write.Findings, full)
	}
}

// TestConcurrentDisjointFanOutsMergeWithoutLoss: two fan-outs with
// disjoint narrowed sets reopen the same pending holder concurrently; the
// reopen merge (row lock in Postgres, the port lock here) keeps the union
// of both stamps and the prior stamp, with no id lost.
func TestConcurrentDisjointFanOutsMergeWithoutLoss(t *testing.T) {
	t.Parallel()

	setA := narrowIDs(1001, 5)
	setB := narrowIDs(2001, 5)
	byID := map[string][]string{}
	for _, id := range append(append([]string{}, setA...), setB...) {
		byID[id] = []string{"holder-a"}
	}
	port := newChunkHolderFanOut(byID)
	port.stored["holder-a"] = []string{"CVE-2026-9000"}
	port.pending["holder-a"] = true

	// Both intents snapshot the shared payload before either goroutine runs:
	// fanOutIntent copies the map, and a copy racing the other claim's
	// UpdateFanOutState write would be a test-only race, not a reopen race.
	intents := []reducercontract.Intent{fanOutIntent(1, port.payload), fanOutIntent(1, port.payload)}
	var wg sync.WaitGroup
	for i, changed := range [][]string{setA, setB} {
		wg.Add(1)
		go func(intent reducercontract.Intent, changed []string) {
			defer wg.Done()
			handler := fanOutHandler(port, &changeWriter{}, nil)
			_, err := handler.fanOutHolders(context.Background(), intent,
				SupplyChainImpactWriteResult{ChangedCVEIDs: changed}, fanout.FanOutCauseAdvisory, fanout.InFlightAtLoadEnd{})
			if err != nil {
				t.Errorf("fanOutHolders() error = %v", err)
			}
		}(intents[i], changed)
	}
	wg.Wait()

	want := finding.UnionSortedStrings(finding.UnionSortedStrings(setA, setB), []string{"CVE-2026-9000"})
	if !slices.Equal(port.stored["holder-a"], want) {
		t.Fatalf("merged stamp = %v, want the union of both fan-outs %v", port.stored["holder-a"], want)
	}
}
