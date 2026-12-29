// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"errors"
	"sync"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// FanOutHolderHotMassRows defines a supply-chain domain constant in the fanout package.
const

// fanOutHolderHotMassRows is the per-id row-mass threshold that isolates
// one lookup id into its own holder-read statement (#10643). A 5-id
// statement over 67k candidate rows ran 9.8 s cold against the 10 s guard,
// so 10k rows sits about 7x under the observed timeout mass at the same
// query shape; a linear read of the single-hot-id shim worst case
// (~0.78 s) puts a 10k-row statement near 0.5 s, 4x under the 2 s
// per-statement bar. The same budget caps a multi-id statement's combined
// mass, so no statement of two or more ids can rebuild the timed-out
// shape out of sub-threshold ids. A singleton hot id may exceed the
// threshold alone; at or under the routing gate it still runs the shipped
// single holder statement, which passes isolated on direct-only ids.
// Above the gate it reads as key ranges (#10972 H2: member-carrying
// singletons time out as shipped singletons and concurrent direct-only
// singletons breach the 2 s p95 bar, while the key-range read passes
// every set).
FanOutHolderHotMassRows = contractsupply.FanOutHolderHotMassRows

// FanOutHolderReadParallelism defines a supply-chain domain constant in the fanout package.
const

// fanOutHolderReadParallelism bounds how many holder-read statements of
// one pass run concurrently (#10643). Holder reads are I/O-read dominated
// (72% of exec in the production EXPLAIN behind
// (#10564)), so overlapping a
// few statements hides disk waits; one 5-id chunk splits into at most 5
// statements, so 4 drains a fully split chunk in about two waves while
// one pass holds at most 4 read transactions, far under the pool even
// with parallel reducer workers. This is a bound, not a target: cold
// chunks still run one statement with no goroutines.
FanOutHolderReadParallelism = 4

// HolderMassProbeCap bounds the per-id mass the holder-mass probe reports
// (#10681). It sits one row over fanOutHolderHotMassRows, so a capped report
// decides exactly like the true count for the cheap arms and the total: at
// or under the threshold the probe is exact and cold ids pack the same way,
// over the threshold the probe reports the cap and the id still runs alone.
// The member arm is exact at or under HolderMassProbeFillToCapRows and
// saturates above it (split-safe). Operators read the probe mass saturated:
// a probe-hot singleton's max_id_mass_rows tops out at the cap. Routing
// masses top out at gate+1, under the cap since the gate retune
// (fanout-holder-read-cost lane), so the routing update below never exceeds
// the saturated probe report: max stays capped, and key_ranged_ids plus
// holder_statements carry the routing signal. The
// production probe builds its SQL LEAST, CASE saturation value, and
// already-hot short-circuit from this constant while the member-arm LIMIT
// comes from HolderMassProbeFillToCapRows, and the probe-cap guard test
// pins the derivation, so the number lives here alone.
const HolderMassProbeCap = contractsupply.HolderMassProbeCap

// HolderMassProbeFillToCapRows bounds the group-members arm of the holder-mass
// probe (#10681 design B). The arm counts through a per-id LATERAL with
// LIMIT HolderMassProbeFillToCapRows+1 and reports HolderMassProbeCap above
// that many rows, exact at or under it. It sits far under
// fanOutHolderHotMassRows, so cold ids (exact, <= 100 member rows) pack
// exactly as before while the per-id heap fetch stays bounded at cold cost;
// the residual overestimate (a 101st..threshold member row reports the cap)
// only splits more, never less. The postgres probe builds its arm-3 LIMIT
// and CASE from this constant, and the probe-cap guard test pins the value,
// so the number lives here alone beside HolderMassProbeCap.
const HolderMassProbeFillToCapRows = contractsupply.HolderMassProbeFillToCapRows

// HolderMassEstimator is the optional mass probe behind adaptive holder-read
// splitting (#10643). The production probe reports, per requested lookup
// id, how many live finding rows name that id, capped at HolderMassProbeCap
// with one entry for every requested id (zero for no match). Member-arm
// counts above HolderMassProbeFillToCapRows saturate to the cap, so
// mid-band ids intentionally read hot. A port without
// it keeps the legacy shape: one statement per fanOutHolderReadChunk-sized
// chunk. The probe runs under the same 10 s guard as the holder read and
// fails the same way, so a blind pass never proceeds on unmeasured ids.
type HolderMassEstimator = contractsupply.HolderMassEstimator

// FanOutSplitStats counts what adaptive splitting did for one pass: how many
// holder-read statements ran, how many chunks split, how many singleton
// statements ran (hot by mass, or isolated by packing/unknown mass —
// hotIDs overstates "hot", read it as singletons), and the largest measured
// per-id mass. Operators read these on the fan-out span, the summary log
// line, and the result sub-signals.
type FanOutSplitStats struct {
	statements  int
	splitChunks int
	hotIDs      int
	maxMass     int64
	// hotLaneStatements and coldLaneStatements count the executed holder
	// statements per #11520 H2 lane: probe-hot singletons run in the hot
	// lane, every other shipped statement in the cold lane. A key-range
	// read counts its executed statements in the hot lane, so below the
	// gate hot+cold equals statements exactly.
	hotLaneStatements  int
	coldLaneStatements int
	// keyRangedIDs counts hot singleton ids read as key ranges (#10643,
	// gated by HolderKeyRangeMassGate since #10972 H2 A2) and
	// keyRangeStatements the key-range statements they ran. Each key-range
	// statement carries the member arm as its foreign-member token arm
	// (#10643 PR 2), so there is no separate member statement to count.
	keyRangedIDs       int
	keyRangeStatements int
}

// add folds one chunk's stats into the pass total.
func (s *FanOutSplitStats) add(other FanOutSplitStats) {
	s.statements += other.statements
	s.splitChunks += other.splitChunks
	s.hotIDs += other.hotIDs
	s.hotLaneStatements += other.hotLaneStatements
	s.coldLaneStatements += other.coldLaneStatements
	s.keyRangedIDs += other.keyRangedIDs
	s.keyRangeStatements += other.keyRangeStatements
	if other.maxMass > s.maxMass {
		s.maxMass = other.maxMass
	}
}

// PlanHolderReadStatements partitions one fanOutHolderReadChunk-sized chunk of
// lookup ids into the statements the holder read runs, by measured per-id
// row mass. An id over fanOutHolderHotMassRows, or with no measured mass,
// runs alone; cold ids pack in chunk order up to fanOutHolderReadChunk ids
// and a combined fanOutHolderHotMassRows budget. Every input id lands in
// exactly one statement, so the admitted set never changes.
func PlanHolderReadStatements(chunk []string, masses map[string]int64) [][]string {
	var out [][]string
	var cold []string
	var coldMass int64
	flush := func() {
		if len(cold) > 0 {
			out = append(out, cold)
			cold = nil
			coldMass = 0
		}
	}
	for _, id := range chunk {
		mass, ok := masses[id]
		if !ok || mass > FanOutHolderHotMassRows {
			flush()
			out = append(out, []string{id})
			continue
		}
		if len(cold) >= FanOutHolderReadChunk || coldMass+mass > FanOutHolderHotMassRows {
			flush()
		}
		cold = append(cold, id)
		coldMass += mass
	}
	flush()
	return out
}

// holderStatement is one planned holder-read statement: its lookup ids,
// whether it runs as a key-range read (#10972 H2 A2, Lane-1b: a probe-hot
// singleton whose routing mass sits above HolderKeyRangeMassGate, on a port
// with both the routing-mass and key-range seams), and whether it runs in
// the #11520 H2 hot lane (a probe-hot singleton: measured mass over
// fanOutHolderHotMassRows). Every other statement runs the
// already-shipped single holder statement (FindSupplyChainImpactHoldersQuery)
// once.
type holderStatement struct {
	ids    []string
	ranged bool
	hot    bool
}

// h2HotLane reports whether one planned holder statement runs in the hot
// lane: a singleton whose measured probe mass sits over the hot-mass
// threshold. The threshold matches planHolderReadStatements exactly, so a
// statement's lane never moves an id: hot singletons are alone by plan,
// and every other statement (cold packs, unmeasured singletons, the
// no-probe legacy whole) reads cold.
func h2HotLane(ids []string, masses map[string]int64) bool {
	if len(ids) != 1 {
		return false
	}
	mass, ok := masses[ids[0]]
	return ok && mass > FanOutHolderHotMassRows
}

// ReadHolderScopesSplit runs one chunk's holder read as the planned
// statements: one direct call when the plan is a single unranged statement
// (the common case, byte-identical to the legacy call), otherwise the
// statements with bounded parallelism under the same per-statement guard. A
// probe-hot singleton whose routing mass sits above HolderKeyRangeMassGate
// runs as a key-range read when the port has both the routing-mass and
// key-range seams (#10972 H2 A2, Lane-1b). It returns the union of the
// scopes every statement found. A failed probe, routing-mass count, or
// statement fails closed with the
// existing read-error classification and counter, so the pass retries instead
// of proceeding without its holders.
func (h FanoutRunner) ReadHolderScopesSplit(
	ctx context.Context,
	cause string,
	ownScopeID string,
	chunk []string,
) (map[string]struct{}, FanOutSplitStats, error) {
	var stats FanOutSplitStats
	planned := [][]string{chunk}
	var masses map[string]int64
	if est, ok := h.FanOut.(HolderMassEstimator); ok {
		start := time.Now()
		var err error
		masses, err = est.EstimateHolderMasses(ctx, chunk)
		h.ObserveFanOutRead(ctx, telemetry.FanOutReadKindMassProbe, time.Since(start), err)
		if err != nil {
			h.CountFanOutRead(ctx, cause, err, telemetry.FanOutReadSiteHolders)
			return nil, stats, finding.FanOutReadFailure(err, "estimate supply chain impact holder mass")
		}
		planned = PlanHolderReadStatements(chunk, masses)
		for _, id := range chunk {
			if mass, ok := masses[id]; ok && mass > stats.maxMass {
				stats.maxMass = mass
			}
		}
	}
	// #10972 H2 A2 (routing-mass semantics since Lane-1b): the probe
	// saturates every hot id at HolderMassProbeCap, so a probe-hot
	// singleton's routing needs its routing mass. One batched count
	// resolves every probe-hot singleton of the chunk, but only when the
	// port can range: without the key-range seam the count could not move
	// the routing, so it never runs and maxMass stays at the probe cap.
	// Each resolved id above HolderKeyRangeMassGate reads as key-range
	// statements, and everything else reads the shipped single holder
	// statement. Without the routing-mass seam the router cannot tell a
	// mid-band id from a truly hot one, so it keeps the shipped statement:
	// the safe direction is never to range blind. A lookup id over 1,024
	// bytes routes by mass like any other id; the key-range store read runs
	// such a read as its shipped-statement fallback on the same snapshot.
	var hot []string
	for _, ids := range planned {
		if len(ids) == 1 {
			if mass, ok := masses[ids[0]]; ok && mass > FanOutHolderHotMassRows {
				hot = append(hot, ids[0])
			}
		}
	}
	rangeReader, canRange := h.FanOut.(HolderKeyRangeReader)
	ranges := HolderKeyRanges()
	routingMasses := map[string]int64{}
	if canRange && len(hot) > 0 {
		if routingEst, ok := h.FanOut.(HolderRoutingMassEstimator); ok {
			start := time.Now()
			resolved, err := routingEst.EstimateHolderRoutingMasses(ctx, hot)
			h.ObserveFanOutRead(ctx, telemetry.FanOutReadKindMassProbe, time.Since(start), err)
			if err != nil {
				h.CountFanOutRead(ctx, cause, err, telemetry.FanOutReadSiteHolders)
				return nil, stats, finding.FanOutReadFailure(err, "estimate supply chain impact holder routing mass")
			}
			routingMasses = resolved
			// Intentionally retained though currently dead: routing tops
			// out at gate+1 under the probe cap, so this never fires while
			// the gate sits below the cap — and it keeps maxMass correct
			// without a code change if a future retune raises the gate
			// above the cap again.
			for _, id := range hot {
				if mass, ok := resolved[id]; ok && mass > stats.maxMass {
					stats.maxMass = mass
				}
			}
		}
	}
	statements := make([]holderStatement, 0, len(planned))
	for _, ids := range planned {
		stmt := holderStatement{ids: ids, hot: h2HotLane(ids, masses)}
		if canRange && len(ids) == 1 {
			if mass, ok := routingMasses[ids[0]]; ok && mass > HolderKeyRangeMassGate {
				stmt.ranged = true
				stats.keyRangedIDs++
			}
		}
		if !stmt.ranged {
			stats.statements++
			if stmt.hot {
				stats.hotLaneStatements++
			} else {
				stats.coldLaneStatements++
			}
		}
		statements = append(statements, stmt)
	}
	if len(planned) > 1 {
		stats.splitChunks = 1
		for _, ids := range planned {
			if len(ids) == 1 {
				stats.hotIDs++
			}
		}
	}
	if len(statements) == 1 && !statements[0].ranged {
		found, err := h.FindHolderScopes(ctx, ownScopeID, statements[0].ids, h2LaneKind(statements[0]))
		if err != nil {
			h.CountFanOutRead(ctx, cause, err, telemetry.FanOutReadSiteHolders)
			return nil, stats, finding.FanOutReadFailure(err, "find supply chain impact holders")
		}
		set := make(map[string]struct{}, len(found))
		for _, id := range found {
			set[id] = struct{}{}
		}
		return set, stats, nil
	}
	set := make(map[string]struct{})
	var firstErr error
	// Both lanes share one semaphore: the H2 lanes isolate scheduling
	// (hot singletons drain their own queue, cold packs theirs) under the
	// SAME total bound of fanOutHolderReadParallelism, so a burning hot
	// statement never takes more than the shipped budget and a cold pack
	// still completes beside it.
	sem := make(chan struct{}, FanOutHolderReadParallelism)
	var wg sync.WaitGroup
	// Hot singletons launch first: they are the statements that can burn
	// toward the guard, so they must never wait behind a cold queue.
	var hotLane, coldLane []holderStatement
	for _, stmt := range statements {
		if stmt.hot {
			hotLane = append(hotLane, stmt)
		} else {
			coldLane = append(coldLane, stmt)
		}
	}
	runner := &h2LaneRunner{
		handler: h, rangeReader: rangeReader, ranges: ranges,
		ownScopeID: ownScopeID, set: set, stats: &stats,
	}
	for _, lane := range [][]holderStatement{hotLane, coldLane} {
		for _, stmt := range lane {
			wg.Add(1)
			sem <- struct{}{}
			go func(stmt holderStatement) {
				defer wg.Done()
				defer func() { <-sem }()
				runner.run(ctx, stmt)
			}(stmt)
		}
	}
	wg.Wait()
	// Wait returns after every lane goroutine, so these reads need no
	// lock: they observe only completed writes.
	set, firstErr = runner.set, runner.firstErr
	if firstErr != nil {
		h.CountFanOutRead(ctx, cause, firstErr, telemetry.FanOutReadSiteHolders)
		return nil, stats, finding.FanOutReadFailure(firstErr, "find supply chain impact holders")
	}
	return set, stats, nil
}

// h2LaneRunner carries one chunk's lane-execution state: the union set,
// the first error (fail-closed), and the lane stats. Both lanes share one
// runner, so the union, error, and counting behavior match the shipped
// single-queue path exactly; only the launch order is laned.
type h2LaneRunner struct {
	handler     FanoutRunner
	rangeReader HolderKeyRangeReader
	ranges      []HolderKeyRange
	ownScopeID  string
	mu          sync.Mutex
	set         map[string]struct{}
	firstErr    error
	stats       *FanOutSplitStats
}

// run executes one planned holder statement: the shipped text under the
// same per-statement guard, attributing the read to its lane. For a ranged
// hot singleton (#11974), it runs a single coalesced open key-range statement
// carrying all 17 token buckets first, falling back to the 16-range split
// only when the coalesced read returns ErrFanOutReadTimeout. The union, the
// first error, and the executed-statement counts are shared across the lanes,
// so they stay under the runner's mutex, the way the shipped path guarded its
// own.
func (r *h2LaneRunner) run(ctx context.Context, stmt holderStatement) {
	var found []string
	var err error
	var rangedStmts int
	if stmt.ranged {
		found, rangedStmts, err = r.runRanged(ctx, stmt.ids)
	} else {
		found, err = r.handler.FindHolderScopes(ctx, r.ownScopeID, stmt.ids, h2LaneKind(stmt))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if stmt.ranged {
		// The statement counts come from every ranged read that actually ran:
		// 1 for the coalesced open statement (or a long-id fallback), plus the
		// 16-range split statements if the coalesced read timed out. A ranged
		// read is a hot singleton's read, so its executed statements count in
		// the hot lane.
		r.stats.keyRangeStatements += rangedStmts
		r.stats.statements += rangedStmts
		r.stats.hotLaneStatements += rangedStmts
	}
	if err != nil {
		if r.firstErr == nil {
			r.firstErr = err
		}
		return
	}
	for _, id := range found {
		r.set[id] = struct{}{}
	}
}

// runRanged executes a hot singleton's key-range holder read (#11974): one
// coalesced open statement covering all 17 foreign-member token buckets plus
// both loose index scans on a single snapshot, falling back to the 16-range
// split only on a per-statement timeout (ErrFanOutReadTimeout with a live
// caller context and non-fallback read).
func (r *h2LaneRunner) runRanged(ctx context.Context, ids []string) ([]string, int, error) {
	nonCVE := LookupHoldsNonCVEID(ids)
	coalesced := []HolderKeyRange{{}}
	read, err := r.execKeyRangeRead(ctx, ids, coalesced, nonCVE)
	executed := len(read.Statements)
	if err == nil {
		return read.Scopes, executed, nil
	}
	if !errors.Is(err, finding.ErrFanOutReadTimeout) || ctx.Err() != nil || read.Fallback || len(r.ranges) <= 1 {
		return nil, executed, err
	}
	splitRead, splitErr := r.execKeyRangeRead(ctx, ids, r.ranges, nonCVE)
	executed += len(splitRead.Statements)
	if splitErr != nil {
		return nil, executed, splitErr
	}
	return splitRead.Scopes, executed, nil
}

func (r *h2LaneRunner) execKeyRangeRead(ctx context.Context, ids []string, ranges []HolderKeyRange, nonCVE bool) (HolderKeyRangeRead, error) {
	start := time.Now()
	read, err := r.rangeReader.FindHolderScopesByKeyRange(ctx, r.ownScopeID, ids, ranges)
	r.handler.ObserveFanOutRead(ctx, telemetry.FanOutReadKindHoldersKeyRangeRead, time.Since(start), err)
	for _, done := range read.Statements {
		r.handler.ObserveFanOutRead(ctx, done.Kind, done.Duration, done.Err)
		r.handler.NoteKeyRangeStatement(ctx, done, len(ranges), nonCVE, read.Fallback)
	}
	return read, err
}

// h2LaneKind names the read-duration kind for one unranged holder
// statement: the hot lane for a probe-hot singleton, the cold lane for
// every other shipped statement. The statement text, guard, and fences
// are identical; only the lane label differs, so a 3 AM operator sees
// which lane burned the guard.
func h2LaneKind(stmt holderStatement) string {
	if stmt.hot {
		return telemetry.FanOutReadKindHoldersHot
	}
	return telemetry.FanOutReadKindHoldersCold
}

// FindHolderScopes runs one shipped holder statement and records its
// duration under the given lane read kind.
func (h FanoutRunner) FindHolderScopes(ctx context.Context, ownScopeID string, ids []string, kind string) ([]string, error) {
	start := time.Now()
	found, err := h.FanOut.FindHolderScopes(ctx, ownScopeID, ids)
	h.ObserveFanOutRead(ctx, kind, time.Since(start), err)
	return found, err
}
