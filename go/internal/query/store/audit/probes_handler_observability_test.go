// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// observabilityAssetsHandlerProbes drives the fleet observability asset
// family (observability.dashboards.list, observability.rules.list,
// observability.signals.list) through the production-wired observability
// assets handler (#11212).
//
// The graph-bound variant of each route sends workload, repository, and
// PagerDuty service filters so the graph asset binder runs; the derived
// name-selector variant renames the repository selector the same way. Each
// capability also drives the two sibling routes once: the shared
// writeAssetReadFailure switch names all three capability constants, so the
// route source walk credits every capability with all three routes, and the
// three declarations are identical, so a sibling browse is audited against
// the same stores its own route reads.
func observabilityAssetsHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredObservabilityAssetsHandler(sql, graph), target, "")
		}}
	}
	routes := []struct{ capability, label, target string }{
		{"observability.dashboards.list", "dashboards", "/api/v0/observability/dashboards"},
		{"observability.rules.list", "rules", "/api/v0/observability/rules"},
		{"observability.signals.list", "signals", "/api/v0/observability/signals"},
	}
	var out []handlerProbe
	for _, r := range routes {
		out = append(out,
			get(r.capability, "browse", r.target+"?limit=10"),
			get(r.capability, "filtered",
				r.target+"?provider=grafana&state=firing&severity=critical&namespace=prod"+
					"&service_name=checkout&scope_id=scope:a&q=checkout&limit=10"),
			get(r.capability, "graph bound",
				r.target+"?limit=10&workload_id=w&repo_id="+canonicalProbeRepo+"&pagerduty_service_id=PSVC1"),
		)
		for _, sibling := range routes {
			if sibling.capability != r.capability {
				out = append(out, get(r.capability, "sibling "+sibling.label+" route", sibling.target+"?limit=10"))
			}
		}
	}
	return out
}

// TestObservabilityAssetsHandlerProbesCatchUndeclaredRead is the seeded
// RED/GREEN pair for the observability asset family (#11212). RED: each
// capability fails a planted declaration missing a store its route reads
// (the asset read table on the browse and filtered shapes, and the graph on
// the graph-bound shape). GREEN: the matrix declarations pass the family
// probes as measured.
func TestObservabilityAssetsHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := observabilityAssetsHandlerProbes()
	measured := measureProbes(probes)
	assetTable := audit.ReadTablePrefix + "observability_assets_current"
	drops := []struct{ capability, store string }{
		{"observability.dashboards.list", assetTable},
		{"observability.dashboards.list", audit.StoreGraph},
		{"observability.rules.list", assetTable},
		{"observability.rules.list", audit.StoreGraph},
		{"observability.signals.list", assetTable},
		{"observability.signals.list", audit.StoreGraph},
	}
	for _, d := range drops {
		planted := map[string][]string{}
		for capability, stores := range declared {
			planted[capability] = stores
		}
		planted[d.capability] = withoutStore(declared[d.capability], d.store)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), d.capability), func(p string) bool {
			return strings.Contains(p, d.store)
		}) {
			t.Errorf("RED: %s without %s passes its probes", d.capability, d.store)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, d := range drops {
		for _, problem := range problemsNaming(green, d.capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
