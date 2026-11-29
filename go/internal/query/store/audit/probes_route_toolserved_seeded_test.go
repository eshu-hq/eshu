// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Planted capabilities and routes for the tool-served route seeded pairs.
const (
	seedToolCapability  = "seed.tool_served"
	seedOtherCapability = "seed.other"
	seedCredited        = "seed.credited"
	seedCreditedTwo     = "seed.credited_two"
	seedToolRoute       = "POST /seed/tool-route"
	seedRequiredRoute   = "GET /seed/required"
)

// routes builds one capability's route set.
func routes(patterns ...string) map[string]bool {
	out := map[string]bool{}
	for _, pattern := range patterns {
		out[pattern] = true
	}
	return out
}

func hasPrefixed(problems []string, prefix string) bool {
	return slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, prefix) })
}

// TestRouteGuardAcceptsAProbeOnItsOwnToolRoute is the seeded RED/GREEN pair for
// the tool-served route rule of routeCoverageProblems. GREEN: a probe filed
// under a capability on a route that capability's own matrix tool dispatches
// to is not misfiled, though the source credits the route to another
// capability. RED: the same probe with an empty tool-served set, on a route
// only another capability's tool dispatches to, and on no registered route
// (even with "" planted in the tool-served set) is misfiled; and a probe of a
// tool route does not satisfy a required route it does not drive.
func TestRouteGuardAcceptsAProbeOnItsOwnToolRoute(t *testing.T) {
	required := map[string]map[string]bool{seedToolCapability: {}}
	probed := map[string]map[string]bool{seedToolCapability: routes(seedToolRoute)}
	misfiled := seedToolCapability + ": a probe drives " + seedToolRoute + ", which the source does not attribute to it"

	own := map[string]map[string]bool{seedToolCapability: routes(seedToolRoute)}
	if got := routeCoverageProblems(required, own, probed, nil, nil, nil); len(got) != 0 {
		t.Errorf("GREEN: a probe on its capability's own tool route fails: %v", got)
	}
	if got := routeCoverageProblems(required, map[string]map[string]bool{seedToolCapability: {}}, probed, nil, nil, nil); !hasPrefixed(got, misfiled) {
		t.Errorf("RED: with an empty tool-served set: want %q, got %v", misfiled, got)
	}
	other := map[string]map[string]bool{seedOtherCapability: routes(seedToolRoute)}
	if got := routeCoverageProblems(required, other, probed, nil, nil, nil); !hasPrefixed(got, misfiled) {
		t.Errorf("RED: a route only another capability's tool dispatches to: want %q, got %v", misfiled, got)
	}
	unrouted := map[string]map[string]bool{seedToolCapability: routes("")}
	want := seedToolCapability + ": a probe request matched no registered route"
	if got := routeCoverageProblems(required, unrouted, unrouted, nil, nil, nil); !hasPrefixed(got, want) {
		t.Errorf("RED: an unrouted probe: want %q, got %v", want, got)
	}
	needsOther := map[string]map[string]bool{seedToolCapability: routes(seedRequiredRoute)}
	got := routeCoverageProblems(needsOther, own, probed, nil, nil, nil)
	if want := seedToolCapability + ": no probe drives " + seedRequiredRoute; !hasPrefixed(got, want) {
		t.Errorf("RED: a tool-route probe stands in for a required route: want %q, got %v", want, got)
	}
	if hasPrefixed(got, misfiled) {
		t.Errorf("GREEN: the tool-route probe itself reads as misfiled: %v", got)
	}
}

// TestCrossDeclarationCatchesACreditedCapabilityThatOmitsTheRead is the seeded
// RED/GREEN pair for crossDeclarationProblems. A probe of a capability on its
// own tool route that the source credits to other capabilities must read
// within the declaration of every credited capability whose probes count.
// RED: one credited capability omits the read, and when two are credited the
// one that omits it fails although the other declares it. GREEN: each credited
// capability declares the read, a credited capability whose probes do not
// count is skipped, and a route the source credits to the probe's own
// capability needs no cross-check.
func TestCrossDeclarationCatchesACreditedCapabilityThatOmitsTheRead(t *testing.T) {
	toolServed := map[string]map[string]bool{seedToolCapability: routes(seedToolRoute)}
	reads := []probeRead{{
		capability: seedToolCapability, variant: "planted", routes: []string{seedToolRoute},
		used: audit.Used{Stores: map[string]string{audit.StoreGraph: "MATCH (n)"}},
	}}
	credits := map[string]map[string]bool{seedCredited: routes(seedToolRoute)}
	counted := map[string]map[string]bool{seedCredited: routes(seedToolRoute)}
	omits := map[string][]string{seedToolCapability: {audit.StoreGraph}, seedCredited: {audit.StoreContentSearch}}
	want := seedToolCapability + " / planted drives " + seedToolRoute + ", which the source credits to " + seedCredited
	if got := crossDeclarationProblems(omits, credits, counted, toolServed, reads); !hasPrefixed(got, want) {
		t.Errorf("RED: the credited capability omits the read: want %q, got %v", want, got)
	}
	declares := map[string][]string{seedToolCapability: {audit.StoreGraph}, seedCredited: {audit.StoreContentSearch, audit.StoreGraph}}
	if got := crossDeclarationProblems(declares, credits, counted, toolServed, reads); len(got) != 0 {
		t.Errorf("GREEN: the credited capability declares the read: %v", got)
	}

	twoCredits := map[string]map[string]bool{seedCredited: routes(seedToolRoute), seedCreditedTwo: routes(seedToolRoute)}
	twoCounted := map[string]map[string]bool{seedCredited: routes(seedToolRoute), seedCreditedTwo: routes(seedToolRoute)}
	split := map[string][]string{seedToolCapability: {audit.StoreGraph}, seedCredited: {audit.StoreGraph}, seedCreditedTwo: {audit.StoreContentSearch}}
	got := crossDeclarationProblems(split, twoCredits, twoCounted, toolServed, reads)
	if want := seedToolCapability + " / planted drives " + seedToolRoute + ", which the source credits to " + seedCreditedTwo; !hasPrefixed(got, want) {
		t.Errorf("RED: every credited capability, not their union: want %q, got %v", want, got)
	}
	if hasPrefixed(got, seedToolCapability+" / planted drives "+seedToolRoute+", which the source credits to "+seedCredited+":") {
		t.Errorf("GREEN: the credited capability that declares the read fails: %v", got)
	}

	if got := crossDeclarationProblems(omits, credits, map[string]map[string]bool{}, toolServed, reads); len(got) != 0 {
		t.Errorf("GREEN: a credited capability whose probes do not count is cross-checked: %v", got)
	}
	ownCredit := map[string]map[string]bool{seedCredited: routes(seedToolRoute), seedToolCapability: routes(seedToolRoute)}
	if got := crossDeclarationProblems(omits, ownCredit, counted, toolServed, reads); len(got) != 0 {
		t.Errorf("GREEN: a route the source credits to the probe's capability is cross-checked: %v", got)
	}
}

// TestToolServedRoutesDeriveFromTheProductionRouter pins the derivation on the
// real tree: symbol_graph.decorators's execute_language_query tool dispatches
// to the language query route, code_quality.dead_code's tools do not, and no
// capability holds the empty pattern of an unrouted request. A planted
// unrouted dispatch pins the last rule, since the real tree has none.
func TestToolServedRoutesDeriveFromTheProductionRouter(t *testing.T) {
	const languageQuery = "POST /api/v0/code/language-query"
	served := toolServedRoutes(t)
	if !served["symbol_graph.decorators"][languageQuery] {
		t.Errorf("symbol_graph.decorators does not map to %s: %v", languageQuery, served["symbol_graph.decorators"])
	}
	if served["code_quality.dead_code"][languageQuery] {
		t.Errorf("code_quality.dead_code maps to %s, which none of its tools dispatches", languageQuery)
	}
	for capability, patterns := range served {
		if patterns[""] {
			t.Errorf("%s holds the empty pattern of an unrouted request", capability)
		}
	}
	planted := toolServedFrom([]toolDispatch{
		{capability: seedToolCapability, tool: "seed_tool", method: "POST", path: "/seed/unrouted"},
		{capability: seedToolCapability, tool: "seed_tool", method: "POST", path: "/seed/tool-route", pattern: seedToolRoute},
	})
	if planted[seedToolCapability][""] || !planted[seedToolCapability][seedToolRoute] {
		t.Errorf("toolServedFrom keeps an unrouted dispatch or drops a routed one: %v", planted)
	}
}
