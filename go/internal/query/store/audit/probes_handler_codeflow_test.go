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

// codeFlowHandlerProbes drives the four code-flow capabilities
// (code_flow.cfg_summary, code_flow.pdg_summary, code_flow.reaching_def,
// code_flow.taint_path) through the production-wired CodeHandler (#11212).
//
// Each probe sends canonicalProbeRepo so nameSelectorProbes also derives its
// name-selector variant (which exercises selector.ResolveExactForAccess), and
// includes a filtered variant exercising language, file_path, symbol, line,
// and offset filters on the production POST /api/v0/code/flow/* routes.
func codeFlowHandlerProbes() []handlerProbe {
	post := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredCodeHandler(sql, graph, ""), target, body)
		}}
	}
	const (
		repoBody   = `{"repo_id":"` + canonicalProbeRepo + `","limit":10}`
		filterBody = `{"repo_id":"` + canonicalProbeRepo + `","language":"go","file_path":"a.go","symbol":"F","line":3,"limit":10,"offset":5}`
	)
	routes := []struct{ capability, target string }{
		{"code_flow.cfg_summary", "/api/v0/code/flow/cfg-summary"},
		{"code_flow.pdg_summary", "/api/v0/code/flow/pdg-summary"},
		{"code_flow.reaching_def", "/api/v0/code/flow/reaching-def"},
		{"code_flow.taint_path", "/api/v0/code/flow/taint-path"},
	}
	var out []handlerProbe
	for _, r := range routes {
		out = append(out,
			post(r.capability, "repository anchored", r.target, repoBody),
			post(r.capability, "filtered", r.target, filterBody),
		)
	}
	return out
}

// TestCodeFlowHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN pair
// for the code-flow family (#11212). RED: each capability fails a planted
// declaration missing a store its route reads (fact_records_collector on the
// canonical request and graph on the name-selector fallback). GREEN: the
// matrix declarations pass the family probes as measured.
func TestCodeFlowHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	base := codeFlowHandlerProbes()
	probes := append(base, nameSelectorProbes(base)...)
	measured := measureProbes(probes)
	drops := []struct{ capability, store string }{
		{"code_flow.cfg_summary", audit.StoreFactRecordsCollector},
		{"code_flow.cfg_summary", audit.StoreGraph},
		{"code_flow.pdg_summary", audit.StoreFactRecordsCollector},
		{"code_flow.pdg_summary", audit.StoreGraph},
		{"code_flow.reaching_def", audit.StoreFactRecordsCollector},
		{"code_flow.reaching_def", audit.StoreGraph},
		{"code_flow.taint_path", audit.StoreFactRecordsCollector},
		{"code_flow.taint_path", audit.StoreGraph},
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
