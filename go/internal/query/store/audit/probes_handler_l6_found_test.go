// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The reach pins for the L6 found-path probes (#11212): each pins that a
// seeded or graph-hit probe walks its route past the lookup that answers
// not-found on an empty store, so the reads behind a found incident, service,
// workload or delta-overlaid repository are audited. Each reads the registered
// runs (registeredRunsFor); only the planted RED drives a probe live.

// incidentFoundPathReads is every statement the incident context route issues
// for a found incident under the production wiring, in the order it issues
// them. The review work-item reads are not in it: they need a selected commit
// from the runtime evidence, which needs the service catalog, image and CI/CD
// ports serve_router.go does not attach to the incident store.
var incidentFoundPathReads = []string{
	incidentsql.ListIncidentsQuery,
	incidentsql.ListTimelineQuery,
	incidentsql.ListChangeCandidatesQuery,
	incidentsql.ListDeclaredPagerDutyRoutingQuery,
	incidentsql.ListAppliedPagerDutyRoutingQuery,
	incidentsql.ListObservedPagerDutyRoutingQuery,
	incidentsql.ListRoutingCoverageWarningsQuery,
	incidentsql.ListServiceCatalogOperationalLinksQuery,
}

// TestIncidentProbeReachesEveryRead pins that the incident found variants
// issue every read of the found path, in order, and that the seed is what
// reaches them: the same request shapes on an empty database issue the anchor
// read alone.
func TestIncidentProbeReachesEveryRead(t *testing.T) {
	for _, r := range registeredRunsFor(t, incidentHandlerProbes()) {
		want := incidentFoundPathReads[:1]
		if strings.HasSuffix(r.probe.variant, "incident found") {
			want = incidentFoundPathReads
		}
		var sent []string
		for _, statement := range r.statements {
			sent = append(sent, statement.SQL)
		}
		if !slices.Equal(sent, want) {
			t.Errorf("%s: issued %d statements, want the %d reads of its path in order", r.probe.variant, len(sent), len(want))
		}
	}
}

// contextFoundPathFragment is carried by the resolved relationship read the
// service query enrichment issues for a found workload, which no route reaches
// while its lookup answers not-found.
const contextFoundPathFragment = "FROM resolved_relationships"

// TestContextFoundPathProbesReachTheEnrichment pins that the graph-hit variants
// of the service and workload context and story probes pass the workload
// lookup and issue the enrichment reads, and that the hit is what reaches
// them: the empty-graph runs of the same probes issue none. RED: the workload
// context probe on its former selector (w, not hitRow's id) answers not-found
// on the same graph hit and issues no enrichment read.
func TestContextFoundPathProbesReachTheEnrichment(t *testing.T) {
	var base []handlerProbe
	for _, p := range contextOverviewHandlerProbes() {
		if slices.Contains([]string{"service context", "service context, environment", "workload context", "workload story"}, p.variant) {
			base = append(base, p)
		}
	}
	if len(base) != 4 {
		t.Fatalf("found %d of the 4 service and workload context and story probes", len(base))
	}
	enriched := func(r probeRun) bool {
		return slices.ContainsFunc(r.statements, func(s audit.Statement) bool { return strings.Contains(s.SQL, contextFoundPathFragment) })
	}
	for _, r := range registeredRunsFor(t, base) {
		if enriched(r) {
			t.Errorf("%s: the empty graph reached the enrichment", r.probe.variant)
		}
	}
	for _, r := range registeredRunsFor(t, graphHitProbes(base)) {
		if !enriched(r) {
			t.Errorf("%s: the graph hit did not pass the lookup into the enrichment", r.probe.variant)
		}
	}
	former := withGraphHit(handlerProbe{
		"platform_impact.context_overview", "workload context, former selector",
		func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredEntityHandler(existsAnswering{sql}, graph), "/api/v0/workloads/w/context", "")
		},
	})
	if enriched(runProbe(former)) {
		t.Error("RED: the former selector passed the anchor check; the pin no longer shows what the found row buys")
	}
}

// TestRepositoryContextProbeReachesTheManifestOverlay pins that the repository
// context probe over the delta overlay seed walks its manifest section through
// the overlay on a found repository (the base page, the retention prune probe
// and the overlay inputs), and that the seed is what reaches them: the plain
// repository context probe on the same graph hit reads only the active page.
func TestRepositoryContextProbeReachesTheManifestOverlay(t *testing.T) {
	f := manifestSQLFragments
	var plain, delta []handlerProbe
	for _, p := range contextOverviewHandlerProbes() {
		switch p.variant {
		case "repository context":
			plain = append(plain, withGraphHit(p))
		case repositoryContextDeltaVariant:
			delta = append(delta, withGraphHit(p))
		}
	}
	if len(plain) != 1 || len(delta) != 1 {
		t.Fatalf("found %d plain and %d delta repository context probes, want one each", len(plain), len(delta))
	}
	issued := func(r probeRun, fragment string) bool {
		return slices.ContainsFunc(r.statements, func(s audit.Statement) bool { return strings.Contains(s.SQL, fragment) })
	}
	for _, r := range registeredRunsFor(t, delta) {
		for _, fragment := range []string{f.activePage, f.targets, f.basePage, f.baseLookup, f.pruneProbe, f.overlayInputs} {
			if !issued(r, fragment) {
				t.Errorf("%s: no statement carries %q", r.probe.variant, fragment)
			}
		}
	}
	for _, r := range registeredRunsFor(t, plain) {
		if !issued(r, f.activePage) {
			t.Errorf("%s: the manifest section did not run", r.probe.variant)
		}
		for _, fragment := range []string{f.basePage, f.pruneProbe, f.overlayInputs} {
			if issued(r, fragment) {
				t.Errorf("%s: the empty database reached %q", r.probe.variant, fragment)
			}
		}
	}
}
