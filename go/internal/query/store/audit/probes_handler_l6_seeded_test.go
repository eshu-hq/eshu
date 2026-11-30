// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
)

// TestAuditCatchesTheContextDeclarations is the seeded RED/GREEN pair for the
// L6 declaration corrections (#11212). Before them the matrix declared
// platform_impact.context_overview without the content, resolved relationship,
// repository ref and retirement reads of its repository routes, the supply
// chain section reads of its intelligence report, and the retention prune
// probe its repository context manifest section runs through the delta
// overlay; relationship_evidence.drilldown without the content and
// content_entity fact reads and that prune probe, which its get_repo_context
// tool reaches on the same route; and incident.context.read without the
// reducer facts its scoped authorizer and the report's incidents_support
// section read and the declared PagerDuty routing read on content_entities
// its found path issues. Each capability fails on the old declaration (the
// matrix minus the added stores) for every added store and passes on the
// matrix.
func TestAuditCatchesTheContextDeclarations(t *testing.T) {
	declared := declaredStores(t)
	const drilldown = "relationship_evidence.drilldown"
	cases := map[string][]string{
		"platform_impact.context_overview": {
			audit.StoreContentSearch,
			audit.ReadTablePrefix + "resolved_relationships",
			audit.ReadTablePrefix + "relationship_generations",
			audit.ReadTablePrefix + "repository_refs",
			audit.ReadTablePrefix + "repository_retirements",
			audit.ReadTablePrefix + "supply_chain_impact_finding_supports",
			audit.ReadTablePrefix + "supply_chain_impact_canonical_winners",
			audit.ReadTablePrefix + "generation_retention_events",
		},
		drilldown:               {audit.StoreContentSearch, audit.StoreFactRecordsCollector, audit.ReadTablePrefix + "generation_retention_events"},
		"incident.context.read": {audit.StoreFactRecordsReducer, audit.StoreContentSearch},
	}
	// drilldown's added stores are read only by the repository context route
	// its get_repo_context tool dispatches, which the tool replay audits.
	replayed := audit.Used{Stores: map[string]string{}}
	for _, r := range toolReplays(t, map[string]bool{drilldown: true}) {
		if r.capability == drilldown {
			maps.Copy(replayed.Stores, r.used.Stores)
		}
	}
	for capability, added := range cases {
		used := usedByHandlerCapability(t, capability)
		if capability == drilldown {
			used = audit.Union(used, replayed)
		}
		var old []string
		for _, store := range declared[capability] {
			if !slices.Contains(added, store) {
				old = append(old, store)
			}
		}
		red := map[string]bool{}
		for _, violation := range audit.UndeclaredFor(capability, old, used) {
			red[violation.Store] = true
		}
		for _, store := range added {
			if !red[store] {
				t.Errorf("RED: %s under the declaration without %s did not fail on it; got %v", capability, store, red)
			}
		}
		if got := audit.UndeclaredFor(capability, declared[capability], used); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}

// TestExistsAnsweringReachesTheReportSections is the seeded pair for
// existsAnswering. RED: on a recorder with no default answer a found service's
// report stops at the content reference EXISTS (sql.ErrNoRows) with a 500, so neither
// section source reads anything and the supply chain reads go unaudited.
// GREEN: through existsAnswering the report answers 200 and reaches the
// supply chain readiness read and the incident catalog resolver.
func TestExistsAnsweringReachesTheReportSections(t *testing.T) {
	run := func(wrap bool) (int, audit.Used, []audit.Statement) {
		sql, graph := &audit.Recorder{NoDefault: !wrap}, &audit.GraphRecorder{}
		graph.Rows = func(string) []map[string]any { return []map[string]any{hitRow()} }
		reportSectionsReady(sql)
		var h *serviceintelhttp.ReportHandler
		if wrap {
			h = wiredReportHandler(existsAnswering{sql}, graph, true)
		} else {
			h = wiredReportHandler(sql, graph, true)
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v0/services/svc/intelligence-report", nil))
		return rec.Code, audit.Classify(sql.Statements()...), sql.Statements()
	}
	supports := audit.ReadTablePrefix + "supply_chain_impact_finding_supports"
	resolver := func(statements []audit.Statement) bool {
		return slices.ContainsFunc(statements, func(s audit.Statement) bool { return strings.Contains(s.SQL, "AS service_id") })
	}
	code, used, statements := run(false)
	if _, ok := used.Stores[supports]; code != http.StatusInternalServerError || ok || resolver(statements) {
		t.Fatalf("RED: the recorder with no default answer answered %d, read supports %v, reached the resolver %v; want a 500 before both sections",
			code, ok, resolver(statements))
	}
	code, used, statements = run(true)
	if _, ok := used.Stores[supports]; code != http.StatusOK || !ok || !resolver(statements) {
		t.Fatalf("GREEN: existsAnswering answered %d, read supports %v, reached the resolver %v; want 200 and both sections",
			code, ok, resolver(statements))
	}
}

// TestIncidentSectionRouteGuardsCatchEachPlantedFailure is the seeded pair for
// the incident.context.read sectionRoutes entry. GREEN: its pins hold on the
// real tree. RED: a second holder, a removed incidents_support section probe,
// a handler probe of the route under the capability, and a dropped entry each
// fail.
func TestIncidentSectionRouteGuardsCatchEachPlantedFailure(t *testing.T) {
	const capability = "incident.context.read"
	probed := probedCapabilityRoutes(registeredProbeRuns())
	required, _ := requiredCapabilityRoutes(t, countedRoutes(probed, partialHandlerCapabilities))
	src := sourceRoutesForMatrix(t)
	variants := storeProbeVariants()
	if got := sectionRouteProblems(sectionRoutes, src.holders, required, probed, variants); len(got) != 0 {
		t.Fatalf("GREEN: the section pins fail on the real tree: %v", got)
	}
	holders := map[string]map[string]map[string]bool{}
	for route, byCapability := range src.holders {
		holders[route] = maps.Clone(byCapability)
	}
	holders[intelligenceReportRoute][capability] = map[string]bool{
		"serviceintelhttp.incidentTruth": true, "serviceintelhttp.ReportHandler.planted": true,
	}
	noProbe := maps.Clone(variants)
	noProbe[capability] = slices.DeleteFunc(slices.Clone(variants[capability]),
		func(v string) bool { return strings.HasPrefix(v, intelligenceIncidentsSection) })
	driven := maps.Clone(probed)
	driven[capability] = maps.Clone(probed[capability])
	driven[capability][intelligenceReportRoute] = true
	prefix := capability + ": section route " + intelligenceReportRoute
	for name, got := range map[string][]string{
		prefix + " reaches the capability in":                 sectionRouteProblems(sectionRoutes, holders, required, probed, variants),
		prefix + " has no store probe":                        sectionRouteProblems(sectionRoutes, src.holders, required, probed, noProbe),
		capability + ": a handler probe drives section route": sectionRouteProblems(sectionRoutes, src.holders, required, driven, variants),
	} {
		if !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, name) }) {
			t.Errorf("RED: want a problem starting %q, got %v", name, got)
		}
	}
	missing := routeCoverageAllowances()
	delete(missing[capability], intelligenceReportRoute)
	want := capability + ": no probe drives " + intelligenceReportRoute
	blocked := shapeBlockedCapabilities(t, declaredStores(t))
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partialHandlerCapabilities, missing, blocked); !slices.ContainsFunc(got,
		func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED missing entry: want %q, got %v", want, got)
	}
}

// TestPortGuardReadsTheCoreAPIReportWiring is the seeded pair for the port
// guard's second composition root: the report handler's ports come from
// mountCoreServiceIntelligence (cmd/core-api/main_wiring.go). GREEN: the
// guard finds the three ports and the wired report handler sets them all.
// RED: a report handler with its incident source removed reports that port.
func TestPortGuardReadsTheCoreAPIReportWiring(t *testing.T) {
	spec := probedHandlerPorts[reflect.TypeFor[serviceintelhttp.ReportHandler]()]
	ports := productionPorts(t)[spec.literal]
	for _, field := range []string{"Entities", "Incidents", "SupplyChain"} {
		if !slices.Contains(ports, field) {
			t.Fatalf("the port guard does not read %s.%s from the core-api wiring: %v", spec.literal, field, ports)
		}
	}
	wired := wiredReportHandler(&audit.Recorder{}, &audit.GraphRecorder{}, false)
	if gaps := portGaps(wired, spec, ports); len(gaps) != 0 {
		t.Fatalf("GREEN: the wired report handler reports gaps: %v", gaps)
	}
	under := wiredReportHandler(&audit.Recorder{}, &audit.GraphRecorder{}, false)
	under.Incidents = nil
	if gaps := portGaps(under, spec, ports); len(gaps) != 1 || !strings.Contains(gaps[0], ".Incidents unset") {
		t.Fatalf("RED: the report handler without Incidents did not report that port; got %v", gaps)
	}
}
