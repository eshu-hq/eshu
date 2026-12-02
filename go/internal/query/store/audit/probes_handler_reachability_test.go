// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// reachabilityHandlerProbes drives the supply-chain impact read routes the
// reachability envelope rides: the finding list and the finding explanation.
// Each reachability capability shares the impact list and explain tools, so
// the handler-probed replay holds all seven rows to the same impact finding
// read; these probes give every row handler coverage of the routes its tools
// dispatch to (the route guard rejects any other route, so the aggregate
// count and inventory routes stay supply-chain-only probes).
//
// The targets avoid the repository selector on purpose: a name-selector
// variant would resolve the repository through the content catalog first
// and then the graph, and the reachability rows do not declare the content
// catalog. Name-selector coverage of these shared routes already rides the
// supply probes plus the probeReplays cross-audit. The CVE-anchored list and
// explanation shapes reach
// the finding and explanation statements with only the impact read stores,
// in every winners gate state.
func reachabilityHandlerProbes() []handlerProbe {
	route := func(capability, variant, target string) []handlerProbe {
		var out []handlerProbe
		for _, winners := range []bool{false, true} {
			out = append(out, handlerProbe{capability, variant + winnersGateSuffix(winners), func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				return serve(ctx, wiredSupplyChainHandler(sql, graph, winners), target, "")
			}})
		}
		return append(out, handlerProbe{capability, variant + winnersReadyState, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			sql.Rows = freshWatermark
			return serve(ctx, wiredSupplyChainHandler(sql, graph, true), target, "")
		}})
	}
	var out []handlerProbe
	for _, capability := range reachabilityCapabilities {
		out = append(out, route(capability, "cve", supplyRoot+"impact/findings?limit=10&cve_id=CVE-1")...)
		out = append(out, route(capability, "explain finding", supplyRoot+"impact/explain?finding_id=f1")...)
		out = append(out, route(capability, "explain", supplyRoot+"impact/explain?cve_id=CVE-1&package_id=pkg:npm/x@1")...)
	}
	return out
}

// TestReachabilityHandlerProbesCoverEveryEcosystem pins the probe loop to
// the reachability capability list: editing the loop to skip an ecosystem
// fails here; the family size itself is pinned by TestWinnersOnVariants and
// the replay-gap inventory.
func TestReachabilityHandlerProbesCoverEveryEcosystem(t *testing.T) {
	var probed []string
	seen := map[string]bool{}
	for _, p := range reachabilityHandlerProbes() {
		if !seen[p.capability] {
			seen[p.capability] = true
			probed = append(probed, p.capability)
		}
	}
	slices.Sort(probed)
	want := append([]string(nil), reachabilityCapabilities...)
	slices.Sort(want)
	if !slices.Equal(probed, want) {
		t.Errorf("reachability handler probes cover %v, want %v", probed, want)
	}
}
