// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The reach pins for the L6 found-path probes (#11212): each pins that a
// seeded or graph-hit probe walks its route past the lookup that answers
// not-found on an empty store, so the reads behind a found incident, service,
// workload or delta-overlaid repository are audited. Each reads the registered
// runs (registeredRunsFor); only the planted RED drives a probe live.

// incidentFoundPathReads is every statement the incident context route issues
// for a found incident with zero catalog operational links under the production
// wiring, in the order it issues them.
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

type incidentReadStep struct {
	name  string
	match func(audit.Statement) bool
}

func incidentExactSQLStep(name, query string) incidentReadStep {
	return incidentReadStep{name: name, match: func(s audit.Statement) bool { return s.SQL == query }}
}

func incidentOneLinkSteps(tagOnly bool) []incidentReadStep {
	steps := []incidentReadStep{
		incidentExactSQLStep("ListIncidentsQuery", incidentsql.ListIncidentsQuery),
		incidentExactSQLStep("ListTimelineQuery", incidentsql.ListTimelineQuery),
		incidentExactSQLStep("ListChangeCandidatesQuery", incidentsql.ListChangeCandidatesQuery),
		incidentExactSQLStep("ListDeclaredPagerDutyRoutingQuery", incidentsql.ListDeclaredPagerDutyRoutingQuery),
		incidentExactSQLStep("ListAppliedPagerDutyRoutingQuery", incidentsql.ListAppliedPagerDutyRoutingQuery),
		incidentExactSQLStep("ListObservedPagerDutyRoutingQuery", incidentsql.ListObservedPagerDutyRoutingQuery),
		incidentExactSQLStep("ListRoutingCoverageWarningsQuery", incidentsql.ListRoutingCoverageWarningsQuery),
		incidentExactSQLStep("ListServiceCatalogOperationalLinksQuery", incidentsql.ListServiceCatalogOperationalLinksQuery),
		{
			name: "service.ListServiceCatalogCorrelationsQuery",
			match: func(s audit.Statement) bool {
				return s.SQL == service.ListServiceCatalogCorrelationsQuery &&
					len(s.Args) > 0 && s.Args[0] == service.CatalogCorrelationFactKind
			},
		},
		{
			name: "container_image_identity_current_supports",
			match: func(s audit.Statement) bool {
				return strings.Contains(s.SQL, "container_image_identity_current_supports")
			},
		},
	}
	if tagOnly {
		steps = append(steps, incidentExactSQLStep("ListCICDRunCorrelationsByImageRefQuery", incidentsql.ListCICDRunCorrelationsByImageRefQuery))
	} else {
		steps = append(steps, incidentReadStep{
			name: "cicd.listRunCorrelationsQuery",
			match: func(s audit.Statement) bool {
				return strings.Contains(s.SQL, "fact.payload->>'artifact_digest' = $7") &&
					len(s.Args) > 0 && s.Args[0] == "reducer_ci_cd_run_correlation"
			},
		})
	}
	return append(steps,
		incidentExactSQLStep("ListKubernetesCorrelationsByImageQuery", incidentsql.ListKubernetesCorrelationsByImageQuery),
		incidentExactSQLStep("ListPullRequestsByCommitQuery", incidentsql.ListPullRequestsByCommitQuery),
		incidentExactSQLStep("ListWorkItemRecordsByKeyQuery", incidentsql.ListWorkItemRecordsByKeyQuery),
		incidentReadStep{
			name:  "pagerduty_entities_current enrichment lookup",
			match: func(s audit.Statement) bool { return strings.Contains(s.SQL, "FROM pagerduty_entities_current") },
		},
		incidentReadStep{
			name:  "incidents_current enrichment lookup",
			match: func(s audit.Statement) bool { return strings.Contains(s.SQL, "FROM incidents_current") },
		},
	)
}

func incidentFoundSteps() []incidentReadStep {
	steps := make([]incidentReadStep, 0, len(incidentFoundPathReads)+2)
	for _, q := range incidentFoundPathReads {
		steps = append(steps, incidentExactSQLStep("incidentFoundPathRead", q))
	}
	return append(steps,
		incidentReadStep{
			name:  "pagerduty_entities_current enrichment lookup",
			match: func(s audit.Statement) bool { return strings.Contains(s.SQL, "FROM pagerduty_entities_current") },
		},
		incidentReadStep{
			name:  "incidents_current enrichment lookup",
			match: func(s audit.Statement) bool { return strings.Contains(s.SQL, "FROM incidents_current") },
		},
	)
}

// TestIncidentProbeReachesEveryRead pins that the incident found variants
// issue every read of the found path, in order, and that the seeds are what
// reach them: the same request shapes on an empty database issue the anchor
// read alone, while 1-link seeds walk the wired catalog, image, CI/CD,
// Kubernetes, pull-request, and work-item reads.
func TestIncidentProbeReachesEveryRead(t *testing.T) {
	for _, r := range registeredRunsFor(t, incidentHandlerProbes()) {
		switch r.probe.variant {
		case "one catalog link, incident found":
			assertIncidentReadSequence(t, r.probe.variant, r.statements, incidentOneLinkSteps(false))
		case "one catalog link, tag-only image, incident found":
			assertIncidentReadSequence(t, r.probe.variant, r.statements, incidentOneLinkSteps(true))
		default:
			if strings.HasSuffix(r.probe.variant, "incident found") {
				assertIncidentReadSequence(t, r.probe.variant, r.statements, incidentFoundSteps())
				continue
			}
			want := incidentFoundPathReads[:1]
			var sent []string
			for _, statement := range r.statements {
				sent = append(sent, statement.SQL)
			}
			if !slices.Equal(sent, want) {
				t.Errorf("%s: issued %d statements, want the %d reads of its path in order", r.probe.variant, len(sent), len(want))
			}
		}
	}
}

func assertIncidentReadSequence(t *testing.T, variant string, got []audit.Statement, want []incidentReadStep) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: issued %d statements, want %d in order", variant, len(got), len(want))
		return
	}
	for i, step := range want {
		if !step.match(got[i]) {
			t.Errorf("%s: statement[%d] did not match %s; got %q", variant, i, step.name, got[i].SQL)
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
			return serve(ctx, wiredEntityHandler(sql, graph), "/api/v0/workloads/w/context", "")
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
