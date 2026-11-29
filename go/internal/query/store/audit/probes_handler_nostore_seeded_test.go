// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// seedNoStore is the planted capability the no-store seeded pairs file their
// probes under; it declares exactly [status_fixed].
const seedNoStore = "seed.no_store"

// seedRoute is the one route plantedReader mounts.
const seedRoute = "/seed/no-store"

// plantedReader is a seeded handler with one route that issues a SQL read only
// in the state read names, so a seeded pair can prove the no-store rule drives
// that state. The planted statement reads ingestion_scopes, a structural table
// Classify attributes to no store, so the pair also proves the rule counts raw
// reads: status_fixed never excuses even a read that classifies to nothing.
type plantedReader struct {
	sql  *audit.Recorder
	read func(*http.Request) bool
}

func (p plantedReader) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+seedRoute, func(w http.ResponseWriter, r *http.Request) {
		if p.read(r) {
			_, _ = p.sql.QueryContext(r.Context(), "SELECT scope_id FROM ingestion_scopes")
		}
		w.WriteHeader(http.StatusOK)
	})
}

// plantedNoStoreProbe is a no-store probe of seedRoute whose handler reads when
// read reports true for the request, the graph recorder and the wiring state.
func plantedNoStoreProbe(variant string, read func(r *http.Request, graph *audit.GraphRecorder, second bool) bool) noStoreProbe {
	return noStoreProbe{
		capability: seedNoStore, variant: variant, target: seedRoute,
		build: func(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) mounter {
			return plantedReader{sql: sql, read: func(r *http.Request) bool { return read(r, graph, second) }}
		},
	}
}

// seedDeclared is the matrix the seeded pairs audit against.
func seedDeclared() map[string][]string {
	return map[string][]string{
		seedNoStore:                              {statusFixed},
		"supply_chain.impact_findings.aggregate": {"read_table:reducer_supply_chain_impact_finding"},
	}
}

// TestNoStoreRuleCatchesEachPlantedRead is the seeded RED/GREEN pair for the
// no-store probe kind. GREEN: the static scanner contract, filed under a
// status_fixed capability, reads nothing in every state and passes, and so
// does a planted route that never reads. RED: the impact findings count route
// filed the same way fails on its SQL reads; a planted route that reads only
// after a graph hit, only under a scoped grant, or only in the second wiring
// state fails in exactly those variants.
func TestNoStoreRuleCatchesEachPlantedRead(t *testing.T) {
	declared := seedDeclared()
	noStore := map[string]bool{seedNoStore: true}

	clean := []noStoreProbe{
		{capability: seedNoStore, variant: "scanner contract", target: supplyRoot + "vulnerability-scanner/contract", build: supplyChainBuild},
		plantedNoStoreProbe("never reads", func(*http.Request, *audit.GraphRecorder, bool) bool { return false }),
	}
	for _, p := range clean {
		if got := handlerProbeProblems(declared, noStore, noReadVariants(p)); len(got) != 0 {
			t.Errorf("GREEN: %s fails the no-store rule: %v", p.variant, got)
		}
	}

	reading := noStoreProbe{
		capability: seedNoStore, variant: "impact count",
		target: supplyRoot + "impact/findings/count?repository_id=" + canonicalProbeRepo, build: supplyChainBuild,
	}
	if got := handlerProbeProblems(declared, noStore, noReadVariants(reading)); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "declares only status_fixed")
	}) {
		t.Errorf("RED: a status_fixed capability whose route issues SQL passes: %v", got)
	}

	for _, c := range []struct {
		name    string
		markers []string
		read    func(r *http.Request, graph *audit.GraphRecorder, second bool) bool
	}{
		{"graph hit", []string{", graph hit"}, func(_ *http.Request, graph *audit.GraphRecorder, _ bool) bool { return graph.Rows != nil }},
		{"scoped grant", []string{", scoped grant", ", browser session grant"}, func(r *http.Request, _ *audit.GraphRecorder, _ bool) bool {
			_, scoped := auth.AuthContextFromContext(r.Context())
			return scoped
		}},
		{"second wiring state", []string{secondWiringSuffix}, func(_ *http.Request, _ *audit.GraphRecorder, second bool) bool { return second }},
	} {
		got := handlerProbeProblems(declared, noStore, noReadVariants(plantedNoStoreProbe("planted", c.read)))
		if len(got) == 0 {
			t.Errorf("RED: a route that reads only in the %s state passes", c.name)
		}
		for _, problem := range got {
			if !slices.ContainsFunc(c.markers, func(marker string) bool { return strings.Contains(problem, marker) }) {
				t.Errorf("RED %s: a variant outside that state failed: %s", c.name, problem)
			}
		}
	}
}

// TestNoStoreRuleRejectsAMismatchedKind is the seeded pair for the kind and
// declaration matching. RED: a no-store probe filed under a capability that
// declares a store fails, and a status_fixed capability probed only by an
// ordinary handler probe fails, because only the no-store kind runs every
// wiring state. GREEN: the no-store kind under a status_fixed capability passes.
func TestNoStoreRuleRejectsAMismatchedKind(t *testing.T) {
	declared := seedDeclared()
	clean := noStoreProbe{
		capability: seedNoStore, variant: "scanner contract",
		target: supplyRoot + "vulnerability-scanner/contract", build: supplyChainBuild,
	}
	misfiled := clean
	misfiled.capability = "supply_chain.impact_findings.aggregate"
	if got := handlerProbeProblems(declared, map[string]bool{misfiled.capability: true}, misfiled.handlerProbes()); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "a no-store probe needs exactly [status_fixed]")
	}) {
		t.Errorf("RED: a no-store probe under a store-declaring capability passes: %v", got)
	}
	if got := handlerProbeProblems(declared, nil, clean.handlerProbes()); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "probe it with a no-store probe")
	}) {
		t.Errorf("RED: a status_fixed capability with only ordinary handler probes passes: %v", got)
	}
	if got := handlerProbeProblems(declared, map[string]bool{seedNoStore: true}, clean.handlerProbes()); len(got) != 0 {
		t.Errorf("GREEN: the no-store kind under a status_fixed capability fails: %v", got)
	}
}

// TestNoStoreProbesMustDriveTheirAnswer is the seeded pair for the answer
// check: a no-store probe that a route refuses before it answers proves
// nothing about the answer path. RED: the scanner contract's unknown-route
// 400 filed as a no-store probe that expects success fails. GREEN: the whole
// contract answers 200, and the 400 passes once the probe names it.
func TestNoStoreProbesMustDriveTheirAnswer(t *testing.T) {
	refused := noStoreProbe{
		capability: seedNoStore, variant: "unknown route",
		target: supplyRoot + "vulnerability-scanner/contract?route=whole_graph", build: supplyChainBuild,
	}
	if got := noStoreAnswerProblems([]noStoreProbe{refused}); len(got) == 0 {
		t.Error("RED: a no-store probe the route refuses with 400 passes as an answer")
	}
	answered := refused
	answered.target = supplyRoot + "vulnerability-scanner/contract"
	named := refused
	named.status = http.StatusBadRequest
	if got := noStoreAnswerProblems([]noStoreProbe{answered, named}); len(got) != 0 {
		t.Errorf("GREEN: an answered probe and a named refusal fail: %v", got)
	}
}

// TestToolReplayHoldsStatusFixedToZeroReads is the replay half of the seeded
// pair. RED: a replayed request of a status_fixed capability that reads fails
// even when the read classifies to no store, and an exemption on a
// status_fixed capability fails. GREEN: a replayed route that reads nothing
// needs no exemption when its capability declares only status_fixed.
func TestToolReplayHoldsStatusFixedToZeroReads(t *testing.T) {
	declared := map[string][]string{seedNoStore: {statusFixed}}
	quiet := toolReplay{
		capability: seedNoStore, tool: "seed_tool", method: http.MethodGet, pattern: "GET " + seedRoute,
		target: seedRoute, served: true, used: audit.Used{Stores: map[string]string{}},
	}
	if got := toolReplayProblems(declared, []toolReplay{quiet}, nil); len(got) != 0 {
		t.Errorf("GREEN: a status_fixed tool route that reads nothing fails: %v", got)
	}
	reading := quiet
	reading.reads = 1
	if got := toolReplayProblems(declared, []toolReplay{reading}, nil); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "declares only status_fixed")
	}) {
		t.Errorf("RED: a status_fixed tool request that reads passes: %v", got)
	}
	exempt := map[string]map[string]string{seedNoStore: {"seed_tool GET " + seedRoute: "planted"}}
	if got := toolReplayProblems(declared, []toolReplay{quiet}, exempt); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "names a status_fixed capability")
	}) {
		t.Errorf("RED: a replay exemption on a status_fixed capability passes: %v", got)
	}
}

// seedRefuseRoute is the route refuseThenRead mounts.
const seedRefuseRoute = "/seed/refuse-then-read"

// refuseThenRead is a planted handler that refuses a request without id
// before any read, and reads fact_records to answer one with id, so a probe
// of its refusal alone reads nothing while its answer path reads a store.
type refuseThenRead struct{ sql *audit.Recorder }

func (h refuseThenRead) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+seedRefuseRoute, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = h.sql.QueryContext(r.Context(), "SELECT payload FROM fact_records WHERE fact_kind = $1", "reducer_supply_chain_impact_finding")
		w.WriteHeader(http.StatusOK)
	})
}

func refuseThenReadBuild(sql *audit.Recorder, _ *audit.GraphRecorder, _ bool) mounter {
	return refuseThenRead{sql: sql}
}

// TestNoStoreAnswerNeedsAnAnsweringProbePerRoute is the seeded pair for the
// per-route answer rule. RED: a route whose only no-store probe names its 400
// refusal passes the read rule (the refusal reads nothing) but fails the
// answer rule. GREEN: the same probe beside one that drives the 2xx answer
// passes the answer rule, and that answering probe is what the read rule then
// fails on, because the answer reads fact_records.
func TestNoStoreAnswerNeedsAnAnsweringProbePerRoute(t *testing.T) {
	refusal := noStoreProbe{
		capability: seedNoStore, variant: "refused", target: seedRefuseRoute,
		status: http.StatusBadRequest, build: refuseThenReadBuild,
	}
	declared, noStore := seedDeclared(), map[string]bool{seedNoStore: true}
	if got := handlerProbeProblems(declared, noStore, noReadVariants(refusal)); len(got) != 0 {
		t.Fatalf("setup: the refusal probe should read nothing: %v", got)
	}
	want := seedNoStore + ": every no-store probe of GET " + seedRefuseRoute + " names a refusal status"
	if got := noStoreAnswerProblems([]noStoreProbe{refusal}); !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED: a refusal-only route passes the answer rule: want %q, got %v", want, got)
	}
	answer := noStoreProbe{capability: seedNoStore, variant: "answered", target: seedRefuseRoute + "?id=x", build: refuseThenReadBuild}
	if got := noStoreAnswerProblems([]noStoreProbe{refusal, answer}); len(got) != 0 {
		t.Errorf("GREEN: a refusal beside an answering probe fails the answer rule: %v", got)
	}
	if got := handlerProbeProblems(declared, noStore, noReadVariants(answer)); !slices.ContainsFunc(got, func(p string) bool {
		return strings.Contains(p, "declares only status_fixed")
	}) {
		t.Errorf("RED: the answering probe's fact_records read passes the read rule: %v", got)
	}
}

// TestNoStoreBuildersAreOnePerHandlerType is the seeded pair for
// noStoreBuilderProblems. The tool replay keeps one handler per type the
// no-store probes build, so two builders of one type would let the replay
// serve a route through a wiring no probe uses. RED: two different builders
// of the supply chain handler fail. GREEN: one builder shared by two probes
// passes.
func TestNoStoreBuildersAreOnePerHandlerType(t *testing.T) {
	other := func(sql *audit.Recorder, graph *audit.GraphRecorder, _ bool) mounter {
		return wiredSupplyChainHandler(sql, graph, true)
	}
	a := noStoreProbe{capability: seedNoStore, variant: "a", target: supplyRoot + "vulnerability-scanner/contract", build: supplyChainBuild}
	b := a
	b.variant = "b"
	if got := noStoreBuilderProblems([]noStoreProbe{a, b}); len(got) != 0 {
		t.Errorf("GREEN: one builder shared by two probes fails: %v", got)
	}
	b.build = other
	if got := noStoreBuilderProblems([]noStoreProbe{a, b}); len(got) == 0 {
		t.Error("RED: two builders of one handler type pass")
	}
}
