// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// The fleet proof measures what the in-flight read costs a burst. N scopes each
// hold a DISTINCT CVE, so the row read finds no holder and the in-flight read is
// the only fan-out path. All N have a status change queued at once and four
// workers drain them with a padded pass, with the in-flight read on and then off.
const (
	fleetScopes  = 24
	fleetWorkers = 4
	fleetPassPad = 400 * time.Millisecond
	// fleetRatioCeiling is the arbiter's bound: more than this many passes per
	// genuine pass means the in-flight read needs the narrowing in this PR.
	fleetRatioCeiling = 2.5
)

// fleetNoInFlight is the port with the in-flight read removed: the "off" arm.
type fleetNoInFlight struct {
	supplychaincore.SupplyChainImpactFanOut
}

func (fleetNoInFlight) FindInFlightNonMarkerClaims(context.Context, string) ([]supplychaincore.InFlightClaim, error) {
	return nil, nil
}

// fleetCountingFanOut is the "on" arm's port: the real reads, counted. Every
// genuine pass of the burst takes one load-end read (set A) and, because its
// status change changes rows, one fan-out read (set B); the one-hop reruns
// take neither. claims sums the claims set B returned.
type fleetCountingFanOut struct {
	supplychaincore.SupplyChainImpactFanOut
	earlyReads, inFlightReads, claims atomic.Int64
	// heldFlags counts the reopens of fleetHeldScope that reported
	// replay_flagged: they ride the fleet passes' fanout_replay_flagged
	// sub-signal but cost no fleet rerun.
	heldFlags atomic.Int64
}

// fleetHeldScope is one extra findings pass claimed before the burst starts and
// held in flight until it ends. It was claimed before every fleet pass's
// evidence load ended, so the in-flight read must flag it (#10972 D4b): the
// deterministic proof that the on arm still flags what it must.
const fleetHeldScope = "scope:9695:held"

func (f *fleetCountingFanOut) ReopenHolderDetailed(ctx context.Context, holder string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	reopen, err := f.SupplyChainImpactFanOut.ReopenHolderDetailed(ctx, holder, origin)
	if err == nil && holder == fleetHeldScope && reopen.Outcome == supplychaincore.FanOutReplayFlagged {
		f.heldFlags.Add(1)
	}
	return reopen, err
}

func (f *fleetCountingFanOut) SnapshotInFlightNonMarkerClaims(ctx context.Context, own string) ([]supplychaincore.InFlightClaim, error) {
	f.earlyReads.Add(1)
	return f.SupplyChainImpactFanOut.SnapshotInFlightNonMarkerClaims(ctx, own)
}

func (f *fleetCountingFanOut) FindInFlightNonMarkerClaims(ctx context.Context, own string) ([]supplychaincore.InFlightClaim, error) {
	f.inFlightReads.Add(1)
	claims, err := f.SupplyChainImpactFanOut.FindInFlightNonMarkerClaims(ctx, own)
	f.claims.Add(int64(len(claims)))
	return claims, err
}

// fleetPaddedWriter makes a pass take about fleetPassPad between its evidence
// load and its commit, like a pass that does real work.
type fleetPaddedWriter struct {
	inner supplychaincore.SupplyChainImpactWriter
}

func (w fleetPaddedWriter) WriteSupplyChainImpactFindings(ctx context.Context, in supplychaincore.SupplyChainImpactWrite) (supplychaincore.SupplyChainImpactWriteResult, error) {
	time.Sleep(fleetPassPad)
	return w.inner.WriteSupplyChainImpactFindings(ctx, in)
}

type fleetResult struct {
	passes, flagged, reopened, shadowSkipped int64
	// earlyReads, inFlightReads, and claims are the on arm's set A reads, set
	// B reads, and claims set B returned (#10972 D4b); zero on the off arm.
	earlyReads, inFlightReads, claims int64
	// heldFlags is the replay_flagged reopens of fleetHeldScope; heldFlag is
	// its replay bit after the burst.
	heldFlags int64
	heldFlag  bool
	makespan  time.Duration
}

func fleetScope(i int) string { return fmt.Sprintf("scope:9695:fleet:%02d", i) }

func (c *convergence) seedFleetScope(i int) {
	c.t.Helper()
	scope, gen := fleetScope(i), fanOutGen(fleetScope(i), "g1")
	cve, pkg := fmt.Sprintf("CVE-2026-95%02d", i), fmt.Sprintf("pkg:npm/fleet-9695-%02d@1.0.0", i)
	id := func(part string) string { return fmt.Sprintf("fact:9695:fleet:%02d:%s", i, part) }
	fanOutSeedScope(c.t, c.ctx, c.db, scope, "g1")
	c.upsert(
		c.envelope(scope, gen, id("cve"), chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": cve, "cve_id": cve, "source": "nvd", "cvss_score": 7.5, "status": "Analyzed",
		}),
		c.envelope(scope, gen, id("affected"), chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id": cve, "cve_id": cve, "package_id": pkg, "ecosystem": "npm",
			"package_name": fmt.Sprintf("fleet-9695-%02d", i), "affected_versions": []string{"1.0.0"}, "fixed_versions": []string{"1.1.0"},
		}),
		c.envelope(scope, gen, id("consumption"), factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
			"package_id": pkg, "relationship_kind": "consumption", "repository_id": fmt.Sprintf("repository:r_9695_fleet_%02d", i),
			"dependency_range": "1.0.0", "canonical_writes": 1, "evidence_fact_ids": []string{id("manifest")},
		}),
	)
	fanOutSeedItem(c.t, c.ctx, c.db, scope, "g1")
}

// fleetBurst seeds the fleet, settles every scope's first pass one at a time,
// changes every record's status, queues all N passes at once, and drains them with
// concurrent workers until nothing is left. It returns what the burst cost.
func fleetBurst(t *testing.T, inFlight bool) fleetResult {
	t.Helper()
	c := newConvergence(t, false)
	for i := 0; i < fleetScopes; i++ {
		c.seedFleetScope(i)
	}
	c.drain() // first pass of every scope, one at a time: nothing overlaps
	fanOutSeedScope(t, c.ctx, c.db, fleetHeldScope, "g1")
	fanOutSeedItem(t, c.ctx, c.db, fleetHeldScope, "g1")
	held := c.claimTarget(fleetHeldScope)
	if _, err := c.db.ExecContext(c.ctx, `
UPDATE fact_records SET payload = jsonb_set(payload, '{status}', '"Rejected"')
WHERE fact_id LIKE 'fact:9695:fleet:%:cve'`); err != nil {
		t.Fatal(err)
	}
	c.handler.Writer = fleetPaddedWriter{inner: c.handler.Writer}
	counting := &fleetCountingFanOut{SupplyChainImpactFanOut: c.fanOut}
	c.handler.FanOut = counting
	if !inFlight {
		c.handler.FanOut = fleetNoInFlight{c.fanOut}
	}
	for i := 0; i < fleetScopes; i++ {
		c.rerun(fleetScope(i))
	}
	var passes, flagged, reopened, shadowSkipped atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < fleetWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				intent, ok, err := c.queue.Claim(c.ctx)
				if err != nil {
					t.Errorf("claim: %v", err)
					return
				}
				if !ok {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				result, herr := c.handler.Handle(c.ctx, intent)
				if herr != nil {
					t.Errorf("handle %s: %v", intent.ScopeID, herr)
					_ = c.queue.Fail(c.ctx, intent, herr)
					continue
				}
				if strings.HasPrefix(intent.ScopeID, "scope:9695:fleet:") {
					passes.Add(1)
					flagged.Add(int64(result.SubSignals["fanout_replay_flagged"]))
					reopened.Add(int64(result.SubSignals["fanout_reopened"]))
					shadowSkipped.Add(int64(result.SubSignals["fanout_shadow_would_skip"]))
				}
				if aerr := c.queue.Ack(c.ctx, intent, result); aerr != nil {
					t.Errorf("ack: %v", aerr)
				}
			}
		}()
	}
	quiet := 0
	for quiet < 3 && time.Since(start) < 120*time.Second {
		var open int
		if err := c.db.QueryRowContext(c.ctx, `
SELECT count(*) FROM fact_work_items WHERE domain = 'supply_chain_impact'
  AND scope_id LIKE 'scope:9695:fleet:%' AND status <> 'succeeded'`).Scan(&open); err != nil {
			t.Fatal(err)
		}
		if open == 0 {
			quiet++
		} else {
			quiet = 0
		}
		time.Sleep(40 * time.Millisecond)
	}
	makespan := time.Since(start)
	close(stop)
	wg.Wait()
	if quiet < 3 {
		t.Fatalf("fleet did not settle in %s", makespan)
	}
	fleetWantRetracted(t, c)
	return fleetResult{
		passes: passes.Load(), flagged: flagged.Load(), reopened: reopened.Load(), shadowSkipped: shadowSkipped.Load(), makespan: makespan,
		earlyReads: counting.earlyReads.Load(), inFlightReads: counting.inFlightReads.Load(), claims: counting.claims.Load(),
		heldFlags: counting.heldFlags.Load(), heldFlag: fanOutItem(t, c.ctx, c.db, held.IntentID).flag,
	}
}

// fleetWantRetracted checks every scope converged: the status change reached each
// scope's own copy, so the burst measured work that changed the answer. It
// reads the supports table: since #10880 PR-C2 the writer stores findings
// only there.
func fleetWantRetracted(t *testing.T, c *convergence) {
	t.Helper()
	rows, err := c.db.QueryContext(c.ctx, `
SELECT f.scope_id, f.suppression_state FROM supply_chain_impact_finding_supports f
JOIN ingestion_scopes s ON s.scope_id = f.scope_id AND s.active_generation_id = f.generation_id
WHERE f.scope_id LIKE 'scope:9695:fleet:%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var bad []string
	seen := 0
	for rows.Next() {
		var scope, state string
		if err := rows.Scan(&scope, &state); err != nil {
			t.Fatal(err)
		}
		seen++
		if state != "advisory_retracted" {
			bad = append(bad, scope+"="+state)
		}
	}
	sort.Strings(bad)
	if seen != fleetScopes || len(bad) > 0 {
		t.Fatalf("fleet copies: %d of %d scopes have a finding, not retracted: %v", seen, fleetScopes, bad)
	}
}

// TestFanOutRaceFleetBurstCostOfTheInFlightReadLive is the fleet-cost proof the
// arbiter required. With the in-flight read off a burst of N genuine passes costs
// N passes (each scope holds a distinct CVE, so the row read reaches nothing).
// With it on, a changed commit flags the passes that were in flight when its
// evidence load ended (#10972 D4b); a pass claimed later, during the source's
// padded write, loads after it and is not flagged. How many land in each class
// depends on timing, so the on arm pins only what is deterministic: every
// genuine pass took exactly one set A and one set B read, each flag or reopen
// is exactly one rerun, every scope converged (fleetWantRetracted), the cost
// stays under fleetRatioCeiling passes per genuine pass, and fleetHeldScope,
// claimed before the burst and held through it, is flagged: a narrowing that
// flags nothing fails here. TestFanOutRaceHolderClaimedBeforeTheSourceLoadEndedIsFlaggedLive
// is the single-pass twin of that flag-something proof.
func TestFanOutRaceFleetBurstCostOfTheInFlightReadLive(t *testing.T) {
	// Each arm opens its own disposable database, and a missing live DSN skips the
	// whole test before any result is read.
	off := fleetBurst(t, false)
	on := fleetBurst(t, true)
	for _, row := range []struct {
		name string
		r    fleetResult
	}{{"off", off}, {"on", on}} {
		t.Logf("FLEET in_flight_read=%s N=%d W=%d pass=%s passes=%d ratio=%.2f replay_flagged=%d reopened=%d shadow_would_skip=%d in_flight_claims=%d makespan=%.2fs",
			row.name, fleetScopes, fleetWorkers, fleetPassPad, row.r.passes, float64(row.r.passes)/fleetScopes,
			row.r.flagged, row.r.reopened, row.r.shadowSkipped, row.r.claims, row.r.makespan.Seconds())
	}
	if off.passes != fleetScopes || off.flagged != 0 || off.reopened != 0 || off.heldFlag {
		t.Fatalf("read off = %+v, want exactly %d passes and no flags: distinct CVEs leave the row read nothing to reach", off, fleetScopes)
	}
	// A holder that acknowledges between the in-flight read and the reopen statement
	// is reopened, not flagged; either way it costs exactly one rerun. Since #11622 a
	// reopen of a succeeded row whose holder watermark is newer than the origin's
	// fencing token is labelled shadow_would_skip: the row still goes back to
	// pending (PR1 enables no skip), so it also costs exactly one rerun and has
	// its own sub-signal that the equation must include.
	if on.passes != fleetScopes+on.flagged-on.heldFlags+on.reopened+on.shadowSkipped {
		t.Fatalf("read on = %+v, want passes = N + replay_flagged (fleet) - heldFlags + reopened + shadowSkipped: each flag, reopen or shadow-would-skip reopen is exactly one rerun", on)
	}
	if !on.heldFlag || on.heldFlags < 1 {
		t.Fatalf("read on = %+v, want the held pass, claimed before every load ended, flagged: the in-flight read flagged nothing it must", on)
	}
	if ratio := float64(on.passes) / fleetScopes; ratio > fleetRatioCeiling {
		t.Fatalf("read on cost %.2fx genuine passes (%+v), above the %.1fx ceiling: build the narrowing", ratio, on, fleetRatioCeiling)
	}
	// The arm measured the read: each genuine pass read both sets once, and the
	// one-hop reruns read neither.
	if on.earlyReads != fleetScopes || on.inFlightReads != fleetScopes {
		t.Fatalf("read on = %+v, want exactly %d set A and %d set B reads: one of each per genuine pass", on, fleetScopes, fleetScopes)
	}
	if on.flagged > on.claims {
		t.Fatalf("read on = %+v, want replay_flagged <= the claims set B returned", on)
	}
}
