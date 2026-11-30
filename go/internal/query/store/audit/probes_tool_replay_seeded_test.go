// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// nameSelectorCapabilities are the capabilities whose routes take a repository
// selector and declared only content before the tool replay: a repository
// name (the MCP router's "<repo_id>" stand-in argument) misses the content
// catalog and is resolved in the graph.
var nameSelectorCapabilities = []string{
	"code_inventory.structural",
	"code_search.symbol_lookup",
	"code_quality.dead_code",
	"security.hardcoded_secrets",
}

// withoutStore returns declared with store removed.
func withoutStore(declared []string, store string) []string {
	return slices.DeleteFunc(slices.Clone(declared), func(s string) bool { return s == store })
}

// TestToolReplayCatchesAnUndeclaredRead is the seeded pair for the tool replay
// on the real tree. GREEN: the covered capabilities' replayed tool requests
// pass under the matrix. RED: each name-selector capability fails once graph is
// dropped from its declaration, the failure naming its tool request.
func TestToolReplayCatchesAnUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	covered := map[string]bool{}
	for _, capability := range nameSelectorCapabilities {
		covered[capability] = true
	}
	replays := toolReplays(t, covered)
	if got := toolReplayProblems(declared, replays, toolReplayExemptions); len(got) != 0 {
		t.Fatalf("GREEN: the replay fails under the matrix: %v", got)
	}
	for _, capability := range nameSelectorCapabilities {
		planted := maps.Clone(declared)
		planted[capability] = withoutStore(declared[capability], audit.StoreGraph)
		problems := toolReplayProblems(planted, replays, toolReplayExemptions)
		if !slices.ContainsFunc(problems, func(p string) bool {
			return strings.HasPrefix(p, capability+": tool ") && strings.Contains(p, " reads graph ")
		}) {
			t.Errorf("RED: %s without graph did not fail the replay; got %v", capability, problems)
		}
	}
}

// TestToolReplayRuleCatchesEachPlantedFailure plants each failure the replay
// rule reports on a hand-built replay set: an unserved request, a route whose
// every shape reads nothing, and a stale exemption; and shows an exemption
// with a reason clears the zero-read route.
func TestToolReplayRuleCatchesEachPlantedFailure(t *testing.T) {
	declared := map[string][]string{"cap.a": {audit.StoreGraph}}
	read := toolReplay{
		capability: "cap.a", tool: "t", method: "POST", pattern: "POST /a", served: true, reads: 1,
		used: audit.Used{Stores: map[string]string{audit.StoreGraph: "MATCH"}},
	}
	if got := toolReplayProblems(declared, []toolReplay{read}, nil); len(got) != 0 {
		t.Fatalf("GREEN: a served replay of a declared store fails: %v", got)
	}
	silent := toolReplay{capability: "cap.a", tool: "t", method: "POST", pattern: "POST /b", served: true}
	unserved := toolReplay{capability: "cap.a", tool: "t", method: "GET", target: "/nowhere"}
	cases := map[string]struct {
		replays []toolReplay
		exempt  map[string]map[string]string
		want    string
	}{
		"unserved request":         {[]toolReplay{read, unserved}, nil, "cap.a: tool t sends GET /nowhere, which no wired handler serves"},
		"route that reads nothing": {[]toolReplay{read, silent}, nil, "cap.a: every replayed shape of t POST /b reads nothing"},
		"stale exemption": {
			[]toolReplay{read},
			map[string]map[string]string{"cap.a": {"t POST /a": "planted"}},
			"cap.a: replay exemption for t POST /a is stale",
		},
	}
	for name, tc := range cases {
		problems := toolReplayProblems(declared, tc.replays, tc.exempt)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, tc.want) }) {
			t.Errorf("RED %s: want a problem starting %q, got %v", name, tc.want, problems)
		}
	}
	exempt := map[string]map[string]string{"cap.a": {"t POST /b": "planted: validation refuses every shape"}}
	if got := toolReplayProblems(declared, []toolReplay{read, silent}, exempt); len(got) != 0 {
		t.Errorf("GREEN: an exempted zero-read route still fails: %v", got)
	}
}

// TestReplayBlockJudgesEachCapabilityAsAWhole is the seeded pair for
// replayBlockedCapabilities. The replay rule is per route, so a capability
// whose route has one shape that reads nothing beside shapes that read its
// declared stores passes; it must not read as blocked. A capability whose
// every shape of a route reads nothing, or whose shape reads an undeclared
// store, still does.
func TestReplayBlockJudgesEachCapabilityAsAWhole(t *testing.T) {
	declared := map[string][]string{"cap.mixed": {audit.StoreGraph}, "cap.silent": {audit.StoreGraph}, "cap.undeclared": {audit.StoreGraph}}
	reads := func(capability string, stores ...string) toolReplay {
		used := audit.Used{Stores: map[string]string{}}
		for _, store := range stores {
			used.Stores[store] = "planted"
		}
		return toolReplay{capability: capability, tool: "t", method: "POST", pattern: "POST /a", served: true, reads: 1, used: used}
	}
	silent := func(capability string) toolReplay {
		return toolReplay{capability: capability, tool: "t", method: "POST", pattern: "POST /a", served: true}
	}
	blocked := replayBlockedCapabilities(declared, []toolReplay{
		reads("cap.mixed", audit.StoreGraph), silent("cap.mixed"),
		silent("cap.silent"), silent("cap.silent"),
		reads("cap.undeclared", audit.StoreContentSearch),
	}, nil)
	if blocked["cap.mixed"] {
		t.Error("RED: a capability with one zero-read shape beside declared reads on the same route reads as blocked")
	}
	if !blocked["cap.silent"] {
		t.Error("RED: a capability whose every shape of a route reads nothing does not read as blocked")
	}
	if !blocked["cap.undeclared"] {
		t.Error("RED: a capability whose replay reads an undeclared store does not read as blocked")
	}
	// An exemption belongs to its own capability: one planted for another
	// capability, whose replays are not in the set, blocks nothing here.
	other := map[string]map[string]string{"cap.other": {"t POST /x": "planted: validation refuses every shape"}}
	if blocked := replayBlockedCapabilities(declared, []toolReplay{reads("cap.mixed", audit.StoreGraph)}, other); blocked["cap.mixed"] {
		t.Error("RED: another capability's exemption marked cap.mixed blocked")
	}
}

// TestAuditCatchesTheNameSelectorDeclarations is the seeded RED/GREEN pair for
// the graph each name-selector capability now declares, from its handler
// probes alone (the name-selector variants of withNameSelector): it fails
// under the declaration without graph and passes under the matrix.
func TestAuditCatchesTheNameSelectorDeclarations(t *testing.T) {
	declared := declaredStores(t)
	for _, capability := range nameSelectorCapabilities {
		used := usedByHandlerCapability(t, capability)
		if !slices.ContainsFunc(audit.UndeclaredFor(capability, withoutStore(declared[capability], audit.StoreGraph), used),
			func(v audit.Violation) bool { return v.Store == audit.StoreGraph }) {
			t.Errorf("RED: %s under the declaration without graph did not fail on graph", capability)
		}
		if got := audit.UndeclaredFor(capability, declared[capability], used); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}

// TestRouteGuardRequiresAToolRouteCreditedOnlyToAWaivedCapability is the
// seeded pair for the shadow-route rule of requiredCapabilityRoutes and the
// shape-blocked partial rule of routeCoverageProblems. get_repo_context
// (relationship_evidence.drilldown) dispatches the repository context route,
// which the source credits to platform_impact.context_overview: with both
// planted as partial the route is required of drilldown, and is not once a
// credited capability's counted probes drive it. Dropping drilldown's planted
// partial entry then fails on that route. A partial entry planted on a capability whose every route is
// probed (platform_impact.change_surface) reads as stale unless its replay is
// blocked.
func TestRouteGuardRequiresAToolRouteCreditedOnlyToAWaivedCapability(t *testing.T) {
	const drilldown, overview = "relationship_evidence.drilldown", "platform_impact.context_overview"
	const contextRoute = "GET /api/v0/repositories/{repo_id}/context"
	probed := probedCapabilityRoutes(registeredProbeRuns())
	seeded := maps.Clone(partialHandlerCapabilities)
	seeded[overview], seeded[drilldown] = "planted", "planted"
	counted := countedRoutes(probed, seeded)
	required, _ := requiredCapabilityRoutes(t, counted)
	if !required[drilldown][contextRoute] {
		t.Fatalf("RED: %s does not require %s, which its get_repo_context tool dispatches", drilldown, contextRoute)
	}
	plantedCounted := maps.Clone(counted)
	plantedCounted[overview] = map[string]bool{contextRoute: true}
	if shadowed, _ := requiredCapabilityRoutes(t, plantedCounted); shadowed[drilldown][contextRoute] {
		t.Errorf("GREEN: %s still requires %s after a counted probe of %s drives it", drilldown, contextRoute, overview)
	}
	blocked := shapeBlockedCapabilities(t, declaredStores(t))
	partial := maps.Clone(seeded)
	delete(partial, drilldown)
	want := drilldown + ": no probe drives " + contextRoute
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partial, routeCoverageAllowances(), blocked); !slices.ContainsFunc(got,
		func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED: dropping %s's partial entry: want %q, got %v", drilldown, want, got)
	}
	const changeSurface = "platform_impact.change_surface"
	planted := maps.Clone(partialHandlerCapabilities)
	planted[changeSurface] = "planted: a request shape the classifier misreads"
	stale := changeSurface + ": every route is probed"
	isStale := func(p string) bool { return strings.HasPrefix(p, stale) }
	served := toolServedRoutes(t)
	if got := routeCoverageProblems(required, served, probed, planted, routeCoverageAllowances(), map[string]bool{changeSurface: true}); slices.ContainsFunc(got, isStale) {
		t.Errorf("GREEN: a partial entry whose replay is blocked reads as stale: %v", got)
	}
	if got := routeCoverageProblems(required, served, probed, planted, routeCoverageAllowances(), blocked); !slices.ContainsFunc(got, isStale) {
		t.Errorf("RED: without a replay block the planted %s entry should read as stale; got %v", changeSurface, got)
	}
}

// TestToolReplaySubsetMatchesItsOwnBuild keeps toolReplays' subset read
// honest: for a capability the replay covers, the entries read from the full
// replay are exactly a replay built for that capability alone, in order, so
// a test that audits one capability's replays audits the same requests and
// reads either way.
func TestToolReplaySubsetMatchesItsOwnBuild(t *testing.T) {
	covered := map[string]bool{"package_registry.packages.list": true}
	if full, _ := replayedCapabilities(); !full["package_registry.packages.list"] {
		t.Fatal("package_registry.packages.list is not a replayed capability")
	}
	derived, built := toolReplays(t, covered), buildToolReplays(t, covered)
	if len(built) == 0 {
		t.Fatal("the capability's own replay is empty")
	}
	if !reflect.DeepEqual(derived, built) {
		t.Errorf("the full replay's %d entries of the capability differ from its own %d-entry replay", len(derived), len(built))
	}
}
