// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// pastReadiness counts the statements other than the supports readiness
// predicate.
func pastReadiness(statements []audit.Statement) int {
	n := 0
	for _, s := range statements {
		if !strings.Contains(s.SQL, "supply_chain_impact_finding_supports_backfill") {
			n++
		}
	}
	return n
}

// TestFoundStateReachesTheReadsBehindAnExists is the seeded pair for the
// Found state in the store-probe loop and in runProbe. RED: one default run
// answers the supports readiness EXISTS false, so the store refuses before
// its supports read and the handler stops at the readiness 503. GREEN: the
// Found rerun answers it true; the store issues its supports read, and the
// handler reaches the winners watermark behind the readiness check.
func TestFoundStateReachesTheReadsBehindAnExists(t *testing.T) {
	planted := probe{
		"supply_chain.impact_findings.list", "planted, gate on, scope grant, no seeded readiness",
		func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = impact.NewPostgresFindingStoreWithReadStore(recorder, true).
				ListSupplyChainImpactFindings(ctx, impactFilter(granted))
		},
	}
	single := &audit.Recorder{}
	planted.run(context.Background(), single)
	if got := pastReadiness(single.Statements()); got != 0 || single.DefaultFalse() == 0 {
		t.Fatalf("RED: one default run recorded %d statements past readiness with %d default-false answers; "+
			"want the refusal at a false EXISTS", got, single.DefaultFalse())
	}
	run := runStoreProbe(planted)
	if got := pastReadiness(run.statements); got == 0 || !run.found {
		t.Fatalf("GREEN: runStoreProbe found=%v recorded %d statements past readiness; want the Found rerun to reach the supports read",
			run.found, got)
	}

	runs := registeredRunsFor(t, []handlerProbe{{capability: "supply_chain.impact_findings.aggregate", variant: "count" + winnersGateSuffix(true)}})
	sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
	runs[0].probe.run(context.Background(), sql, graph)
	if recordedWatermark(sql) {
		t.Fatal("RED: one default run of the gate-on count route read the watermark; want the readiness refusal first")
	}
	if !runs[0].found || !slices.ContainsFunc(runs[0].statements, func(s audit.Statement) bool {
		return s.SQL == impact.SelectWinnersWatermarkQuery
	}) {
		t.Fatalf("GREEN: the registered gate-on count run found=%v did not read the watermark", runs[0].found)
	}
}

// TestReadyStateReachesTheReadBehindTheWatermark is the seeded pair for the
// supply chain ready state in the handler probes and the replay. RED: the
// gate-on state (with its Found rerun) reads the watermark empty, a building
// read model, and records nothing after it. GREEN: the ready state seeds a
// fresh watermark and reaches the jit-off count statement behind it, in the
// registered probe and in the replay of the same request.
func TestReadyStateReachesTheReadBehindTheWatermark(t *testing.T) {
	const capability = "supply_chain.impact_findings.aggregate"
	runs := registeredRunsFor(t, []handlerProbe{
		{capability: capability, variant: "count" + winnersGateSuffix(true)},
		{capability: capability, variant: "count" + winnersReadyState},
	})
	if got := statementsAfterWatermark(runs[0].statements); len(got) != 0 {
		t.Fatalf("RED: the gate-on run recorded %d statements after the watermark; want none", len(got))
	}
	if got := statementsAfterWatermark(runs[1].statements); !slices.ContainsFunc(got, isJITOff) {
		t.Fatalf("GREEN: the ready run recorded %v after the watermark; want the jit-off statement", got)
	}

	req := capturedToolRequest{method: "GET", target: supplyRoot + "impact/findings/count?repository_id=" + canonicalProbeRepo}
	var out toolReplay
	var parts []audit.Used
	gateOn := replayState{profile: querycontract.ProfileLocalAuthoritative, found: true}
	if sql := replayOnce(context.Background(), req, gateOn, &out, &parts); !recordedWatermark(sql) ||
		len(statementsAfterWatermark(sql.Statements())) != 0 {
		t.Fatal("RED: the replay's gate-on Found state did not stop at an empty watermark")
	}
	ready := gateOn
	ready.ready = true
	if sql := replayOnce(context.Background(), req, ready, &out, &parts); !slices.ContainsFunc(statementsAfterWatermark(sql.Statements()), isJITOff) {
		t.Fatal("GREEN: the replay's ready Found state did not reach the jit-off statement")
	}
	full := replayToolRequest(capability, "planted", req)
	if !full.served || !slices.Contains(full.states, ready) {
		t.Fatalf("GREEN: replayToolRequest served=%v ran %v; want the ready Found state", full.served, full.states)
	}
}

// statementsAfterWatermark returns the statement texts recorded after the
// first winners watermark read of statements.
func statementsAfterWatermark(statements []audit.Statement) []string {
	var out []string
	seen := false
	for _, s := range statements {
		if seen {
			out = append(out, s.SQL)
		}
		seen = seen || s.SQL == impact.SelectWinnersWatermarkQuery
	}
	return out
}

func isJITOff(sql string) bool { return strings.Contains(sql, "set_config('jit'") }
