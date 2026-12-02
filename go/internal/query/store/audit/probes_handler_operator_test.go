// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// operatorHandlerProbes drives the seven handler-probable operator inspection
// reads through the production-wired AdminHandler (#11212). The store probes
// (probes()) drive the store branches with canned rows; these drive the
// handler, so the reads the handler makes before and around its store call
// (the auth filter, the request validation, the evidence join) are audited.
// Each probe POSTs the route's required shape: the bounded reads need limit
// and timeout_ms, the input-invalid read needs scope_id and generation_id,
// and the decisions reads need repository_id and source_run_id. The evidence
// probe sets include_evidence and seeds one decision row, so the handler
// walks the per-decision evidence join and both declared stores are measured;
// an empty recorder would return zero decisions and the evidence loop would
// never run.
func operatorHandlerProbes() []handlerProbe {
	post := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredAdminHandlerAnswering(sql, graph, nil), target, body)
		}}
	}
	return []handlerProbe{
		post("operator.work_items.list", "unfiltered",
			"/api/v0/admin/work-items/query", `{"limit":10}`),
		post("operator.work_items.list", "all filters",
			"/api/v0/admin/work-items/query",
			`{"statuses":["failed"],"scope_id":"scope:a","stage":"reducer","failure_class":"x","limit":10}`),
		post("operator.dead_letters.list", "unfiltered",
			"/api/v0/admin/dead-letters/query", `{"limit":10,"timeout_ms":1000}`),
		post("operator.dead_letters.list", "all filters",
			"/api/v0/admin/dead-letters/query",
			`{"failure_class":"x","domain":"d","scope_id":"scope:a","collector_kind":"git","limit":10,"timeout_ms":1000}`),
		post("operator.reducer_input_invalid_facts.list", "scope generation",
			"/api/v0/admin/input-invalid-facts/query",
			`{"scope_id":"scope:a","generation_id":"g","limit":10,"timeout_ms":1000}`),
		post("operator.reducer_input_invalid_facts.list", "all filters",
			"/api/v0/admin/input-invalid-facts/query",
			`{"scope_id":"scope:a","generation_id":"g","domain":"d","fact_kind":"k","limit":10,"timeout_ms":1000}`),
		post("operator.changed_since_poisoned_links.list", "unfiltered",
			"/api/v0/admin/changed-since/poisoned-links/query", `{"limit":10,"timeout_ms":1000}`),
		post("operator.changed_since_poisoned_links.list", "all filters",
			"/api/v0/admin/changed-since/poisoned-links/query",
			`{"status":"poisoned","scope_id":"scope:a","cursor":"c","limit":10,"timeout_ms":1000}`),
		post("operator.replay_events.list", "unfiltered",
			"/api/v0/admin/replay-events/query", `{}`),
		post("operator.replay_events.list", "all filters",
			"/api/v0/admin/replay-events/query",
			`{"scope_id":"scope:a","work_item_id":"w","failure_class":"x"}`),
		post("operator.decisions.list", "repository and run",
			"/api/v0/admin/decisions/query",
			`{"repository_id":"`+canonicalProbeRepo+`","source_run_id":"run","limit":10}`),
		post("operator.decisions.list", "decision type",
			"/api/v0/admin/decisions/query",
			`{"repository_id":"`+canonicalProbeRepo+`","source_run_id":"run","decision_type":"edge","limit":10}`),
		{
			"operator.decision_evidence.list", "include evidence",
			func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				sql.Rows = canned(cannedRead{"FROM projection_decisions", row(
					"decision:1", "edge", canonicalProbeRepo, "run", "work:1",
					"subject", 0.9, "reason", []byte(`{}`),
					time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				)})
				return serve(ctx, wiredAdminHandlerAnswering(sql, graph, nil),
					"/api/v0/admin/decisions/query",
					`{"repository_id":"`+canonicalProbeRepo+`","source_run_id":"run","include_evidence":true,"limit":10}`)
			},
		},
	}
}

// TestOperatorHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN pair
// for the operator family (#11212). RED: each probed capability fails a
// planted declaration missing one store its route reads. GREEN: the matrix
// declarations pass the family probes as measured.
func TestOperatorHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := operatorHandlerProbes()
	measured := measureProbes(probes)
	// One store per capability the route must read: dropping it from the
	// declaration must fail the family's probes.
	drops := []struct{ capability, store string }{
		{"operator.work_items.list", "read_table:fact_work_items"},
		{"operator.dead_letters.list", "read_table:fact_work_items"},
		{"operator.reducer_input_invalid_facts.list", "read_table:reducer_input_invalid_facts"},
		{"operator.changed_since_poisoned_links.list", "read_table:changed_since_scope_cursor"},
		{"operator.replay_events.list", "read_table:fact_replay_events"},
		{"operator.decisions.list", "read_table:projection_decisions"},
		{"operator.decision_evidence.list", "read_table:projection_decision_evidence"},
		{"operator.decision_evidence.list", "read_table:projection_decisions"},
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
