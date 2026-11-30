// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
)

// sectionRoute is a route that serves a capability only as one section of
// another capability's response. The route, its gate and its top-level truth
// belong to owner; the capability's id is reached only in holders, and the
// section's read is driven through its production source by the store probes
// whose variant starts with probeVariant, with the winners read gate off and on.
type sectionRoute struct {
	owner        string
	holders      []string
	probeVariant string
	reason       string
}

// intelligenceReportRoute is the service intelligence report route
// (serviceintelhttp.ReportHandler), owned by platform_impact.context_overview.
const intelligenceReportRoute = "GET /api/v0/services/{service_name}/intelligence-report"

// intelligenceSupplyChainSection is the variant prefix of the store probes
// that drive the report's supply_chain section source.
const intelligenceSupplyChainSection = "service intelligence report supply_chain section"

// sectionRoutes lists, per capability, the routes that serve it only as a
// section of another capability's response (see sectionRoute). Their reasons
// join routeCoverageExemptions in routeCoverageAllowances, so the route guard
// does not require a handler probe there and reports a stale entry; the pins
// are checked by sectionRouteProblems.
var sectionRoutes = map[string]map[string]sectionRoute{
	"supply_chain.impact_findings.aggregate": {
		intelligenceReportRoute: {
			owner:        "platform_impact.context_overview",
			holders:      []string{"serviceintelhttp.supplyChainTruth"},
			probeVariant: intelligenceSupplyChainSection,
			reason: "serves this capability only as the supply_chain section of the service intelligence report; " +
				"the route, its gate and its top-level truth are platform_impact.context_overview's " +
				"(get_service_intelligence_report). The capability id is reached only in serviceintelhttp.supplyChainTruth, " +
				"and the section's one read, DurableSupplyChainEvidenceSource.SupplyChainInventoryForWorkload over " +
				"impact.PostgresAggregateStore, is probed through that source with the winners read gate off and on",
		},
	},
	"incident.context.read": {intelligenceReportRoute: incidentsSectionRoute},
}

// routeCoverageAllowances merges the reasons of routeCoverageExemptions and
// sectionRoutes: the routes a capability's handler probes may leave undriven.
func routeCoverageAllowances() map[string]map[string]string {
	out := map[string]map[string]string{}
	for capability, routes := range routeCoverageExemptions {
		out[capability] = maps.Clone(routes)
	}
	for capability, routes := range sectionRoutes {
		if out[capability] == nil {
			out[capability] = map[string]string{}
		}
		for route, entry := range routes {
			out[capability][route] = entry.reason
		}
	}
	return out
}

// sectionSourceProbes drives each section source a sectionRoutes entry names
// through its production construction (cmd/core-api/main_wiring.go:
// serviceIntelligenceAggregates and mountCoreServiceIntelligence), once per
// winners read gate state.
func sectionSourceProbes() []probe {
	var out []probe
	for _, winners := range []bool{false, true} {
		out = append(out, probe{
			"supply_chain.impact_findings.aggregate", intelligenceSupplyChainSection + winnersGateSuffix(winners),
			func(ctx context.Context, recorder *audit.Recorder) {
				explainReady(recorder)
				source := serviceintelhttp.NewDurableSupplyChainEvidenceSource(
					impact.NewPostgresAggregateStoreWithReadStore(recorder, winners), nil)
				_, _ = source.SupplyChainInventoryForWorkload(ctx, "workload:w")
			},
		})
	}
	return out
}

// winnersGateSuffix names a winners read gate state in a probe variant.
func winnersGateSuffix(winners bool) string {
	if winners {
		return ", winners read on"
	}
	return ", winners read off"
}

// sectionRouteProblems checks the pins of every sectionRoutes entry:
// the holder pin (the functions holding the capability's constant on the
// route's walk equal the entry's holders), the owner pin (the route is
// required of the owner and no handler probe of the capability drives it),
// and the probe link (a store probe with the entry's variant prefix exists in
// both winners gate states). holders is sourceRoutes.holders; variants maps a
// capability to its store probe variants.
func sectionRouteProblems(sections map[string]map[string]sectionRoute, holders map[string]map[string]map[string]bool,
	required, probed map[string]map[string]bool, variants map[string][]string,
) []string {
	var problems []string
	for _, capability := range sortedKeys(sections) {
		for _, route := range sortedKeys(sections[capability]) {
			entry := sections[capability][route]
			if strings.TrimSpace(entry.reason) == "" {
				problems = append(problems, fmt.Sprintf("%s: section route %s has no reason", capability, route))
			}
			got := sortedKeys(holders[route][capability])
			if want := slices.Sorted(slices.Values(entry.holders)); !slices.Equal(got, want) {
				problems = append(problems, fmt.Sprintf("%s: section route %s reaches the capability in %v, not the pinned %v; "+
					"a holder outside the section serves the route, so waive the capability (partialHandlerCapabilities)",
					capability, route, got, want))
			}
			if !required[entry.owner][route] {
				problems = append(problems, fmt.Sprintf("%s: section route %s is not required of its owner %s", capability, route, entry.owner))
			}
			if probed[capability][route] {
				problems = append(problems, fmt.Sprintf("%s: a handler probe drives section route %s; drop the sectionRoutes entry", capability, route))
			}
			for _, winners := range []bool{false, true} {
				variant := entry.probeVariant + winnersGateSuffix(winners)
				if !slices.Contains(variants[capability], variant) {
					problems = append(problems, fmt.Sprintf("%s: section route %s has no store probe %q", capability, route, variant))
				}
			}
		}
	}
	return problems
}

// storeProbeVariants maps each capability to the variants of its store probes.
func storeProbeVariants() map[string][]string {
	out := map[string][]string{}
	for _, p := range probes() {
		out[p.capability] = append(out[p.capability], p.variant)
	}
	return out
}

// sourceRoutesForMatrix loads the source routes for the matrix capability ids.
func sourceRoutesForMatrix(t *testing.T) sourceRoutes {
	t.Helper()
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(repoRoot(t), "specs"))
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}
	ids := map[string]bool{}
	for _, capability := range matrix.Capabilities {
		ids[capability.Capability] = true
	}
	return loadSourceRoutes(t, ids)
}

// TestSectionRoutesHoldTheirPins runs sectionRouteProblems on the real tree.
func TestSectionRoutesHoldTheirPins(t *testing.T) {
	probed := probedCapabilityRoutes(registeredProbeRuns())
	required, _ := requiredCapabilityRoutes(t, countedRoutes(probed, partialHandlerCapabilities))
	src := sourceRoutesForMatrix(t)
	for _, problem := range sectionRouteProblems(sectionRoutes, src.holders, required, probed, storeProbeVariants()) {
		t.Error(problem)
	}
}

// TestSectionRouteGuardsCatchEachPlantedFailure is the seeded RED/GREEN pair
// for the section route class. GREEN: the real tree passes both the pins and
// the route guard. RED: a second holder on the route, a removed section probe,
// an owner the route does not serve, a handler probe of the route, and (in
// routeCoverageProblems) a stale entry and a missing entry each fail.
func TestSectionRouteGuardsCatchEachPlantedFailure(t *testing.T) {
	const capability = "supply_chain.impact_findings.aggregate"
	probed := probedCapabilityRoutes(registeredProbeRuns())
	required, _ := requiredCapabilityRoutes(t, countedRoutes(probed, partialHandlerCapabilities))
	src := sourceRoutesForMatrix(t)
	variants := storeProbeVariants()
	blocked := shapeBlockedCapabilities(t, declaredStores(t))
	if got := sectionRouteProblems(sectionRoutes, src.holders, required, probed, variants); len(got) != 0 {
		t.Fatalf("GREEN: the section pins fail on the real tree: %v", got)
	}
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partialHandlerCapabilities, routeCoverageAllowances(), blocked); len(got) != 0 {
		t.Fatalf("GREEN: the route guard fails on the real tree: %v", got)
	}

	secondHolder := map[string]map[string]map[string]bool{intelligenceReportRoute: {capability: {
		"serviceintelhttp.supplyChainTruth": true, "serviceintelhttp.ReportHandler.planted": true,
	}}}
	noProbe := map[string][]string{capability: slices.DeleteFunc(slices.Clone(variants[capability]),
		func(v string) bool { return strings.HasPrefix(v, intelligenceSupplyChainSection) })}
	wrongOwner := map[string]map[string]sectionRoute{capability: {intelligenceReportRoute: sectionRoutes[capability][intelligenceReportRoute]}}
	entry := wrongOwner[capability][intelligenceReportRoute]
	entry.owner = "code_quality.dead_code"
	wrongOwner[capability][intelligenceReportRoute] = entry
	driven := map[string]map[string]bool{}
	for c, routes := range probed {
		driven[c] = maps.Clone(routes)
	}
	if driven[capability] == nil {
		driven[capability] = map[string]bool{}
	}
	driven[capability][intelligenceReportRoute] = true
	cases := map[string]struct {
		sections map[string]map[string]sectionRoute
		holders  map[string]map[string]map[string]bool
		probed   map[string]map[string]bool
		variants map[string][]string
		want     string
	}{
		"second holder":    {holders: secondHolder, want: capability + ": section route " + intelligenceReportRoute + " reaches the capability in"},
		"no section probe": {variants: noProbe, want: capability + ": section route " + intelligenceReportRoute + " has no store probe"},
		"wrong owner":      {sections: wrongOwner, want: capability + ": section route " + intelligenceReportRoute + " is not required of its owner"},
		"handler probe":    {probed: driven, want: capability + ": a handler probe drives section route"},
	}
	for name, tc := range cases {
		sections, holders, p, v := tc.sections, tc.holders, tc.probed, tc.variants
		if sections == nil {
			sections = sectionRoutes
		}
		if holders == nil {
			holders = src.holders
		}
		if p == nil {
			p = probed
		}
		if v == nil {
			v = variants
		}
		problems := sectionRouteProblems(sections, holders, required, p, v)
		if !slices.ContainsFunc(problems, func(problem string) bool { return strings.HasPrefix(problem, tc.want) }) {
			t.Errorf("RED %s: want a problem starting %q, got %v", name, tc.want, problems)
		}
	}

	stale := routeCoverageAllowances()
	stale[capability]["GET /api/v0/planted/section"] = "planted"
	want := capability + ": exemption for GET /api/v0/planted/section is stale"
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partialHandlerCapabilities, stale, blocked); !slices.ContainsFunc(got,
		func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED stale entry: want %q, got %v", want, got)
	}
	missing := routeCoverageAllowances()
	delete(missing[capability], intelligenceReportRoute)
	want = capability + ": no probe drives " + intelligenceReportRoute
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partialHandlerCapabilities, missing, blocked); !slices.ContainsFunc(got,
		func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED missing entry: want %q, got %v", want, got)
	}
}
