// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// statusCapabilities are the capabilities statusHandlerProbes drives. Each
// declared exactly [status_fixed] (operations.index_status [status_fixed,
// graph]) before its routes were probed, which hid every status table read.
var statusCapabilities = []string{
	"answer_narration.status",
	"hosted_governance.status",
	"operations.collector_readiness_status",
	"operations.collector_status",
	"operations.evidence_bundle_live",
	"operations.freshness_causality_status",
	"operations.hosted_readiness_status",
	"operations.index_status",
	"operations.ingester_status",
	"operations.operator_control_plane_status",
	"operations.pipeline_status",
	"operations.status",
	"semantic_extraction.status",
}

// statusProbeVariants returns statusHandlerProbes with the derivations
// handlerProbes() applies to it: the graph-hit state and every scoped grant.
// No status route names a repository, so no name-selector variant exists.
func statusProbeVariants() []handlerProbe {
	out := statusHandlerProbes()
	out = append(out, graphHitProbes(out)...)
	return append(out, scopedGrantProbes(out)...)
}

// summarySnapshotsStore is the stored status summary table, read when
// ESHU_STATUS_SUMMARY_READ_ENABLED is on.
const summarySnapshotsStore = "read_table:status_summary_snapshots"

// problemsNaming returns the problems that start with capability.
func problemsNaming(problems []string, capability string) []string {
	var out []string
	for _, problem := range problems {
		if strings.HasPrefix(problem, capability+" ") || strings.HasPrefix(problem, capability+":") {
			out = append(out, problem)
		}
	}
	return out
}

// TestStatusProbesCatchTheStatusFixedDeclarations is the seeded RED/GREEN pair
// for the status capability redeclaration (#11212, #10880 AC1). RED: under
// the old declaration ([status_fixed], or [status_fixed, graph] for the index
// status), each capability fails as an ordinary probe (a status_fixed-only
// capability needs the no-store kind) and as a no-store probe (its routes
// read the status snapshot); the index status fails on its status tables and
// its found-repository retirement read; and dropping one route-specific token
// fails the capability that reads it, and dropping status_summary_snapshots
// fails every capability whose summary-on probe reads it. GREEN: the matrix
// declarations pass every variant.
func TestStatusProbesCatchTheStatusFixedDeclarations(t *testing.T) {
	declared := declaredStores(t)
	probes := statusProbeVariants()
	// Every check below audits the same probe set under another declaration,
	// so the handlers are driven once and their reads reused.
	measured := measureProbes(probes)

	old := map[string][]string{}
	noStore := map[string]bool{}
	for _, capability := range statusCapabilities {
		old[capability] = []string{statusFixed}
		noStore[capability] = true
	}
	old["operations.index_status"] = []string{statusFixed, "graph"}
	delete(noStore, "operations.index_status")
	ordinary := handlerProbeProblemsOf(old, map[string]bool{}, probes, measured)
	asNoStore := handlerProbeProblemsOf(old, noStore, probes, measured)
	for _, capability := range statusCapabilities {
		if capability == "operations.index_status" {
			if !slices.ContainsFunc(problemsNaming(ordinary, capability), func(p string) bool {
				return strings.Contains(p, "read_table:repository_retirements")
			}) {
				t.Errorf("RED: %s under [status_fixed graph] does not report its retirement read: %v", capability, problemsNaming(ordinary, capability))
			}
			continue
		}
		if !slices.ContainsFunc(problemsNaming(ordinary, capability), func(p string) bool {
			return strings.Contains(p, "probe it with a no-store probe")
		}) {
			t.Errorf("RED: %s under [status_fixed] with an ordinary probe does not report the kind mismatch", capability)
		}
		if !slices.ContainsFunc(problemsNaming(asNoStore, capability), func(p string) bool {
			return strings.Contains(p, "status_fixed never excuses a recorded read")
		}) {
			t.Errorf("RED: %s probed as no-store does not report its status snapshot reads", capability)
		}
	}

	dropped := []struct{ capability, store string }{
		{"hosted_governance.status", "read_table:governance_audit_events"},
		{"operations.index_status", "graph"},
		{"operations.index_status", "read_table:repository_retirements"},
		{"operations.hosted_readiness_status", "graph"},
		{"operations.evidence_bundle_live", "graph"},
		{"operations.pipeline_status", "fact_records_collector"},
		{"semantic_extraction.status", "read_table:semantic_extraction_jobs"},
		{"answer_narration.status", "read_table:workflow_claims"},
		{"operations.status", "read_table:fact_work_items"},
	}
	for _, d := range dropped {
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

	// With the stored summary on (the second wiring state, and the answer
	// narration summary probe) every capability but semantic_extraction.status
	// reads status_summary_snapshots: the declarations before #11212 review
	// omitted it, which only a summary-on probe reveals.
	withoutSummary := map[string][]string{}
	for capability, stores := range declared {
		withoutSummary[capability] = stores
	}
	for _, capability := range statusCapabilities {
		if capability != "semantic_extraction.status" {
			withoutSummary[capability] = withoutStore(declared[capability], summarySnapshotsStore)
		}
	}
	summaryProblems := handlerProbeProblemsOf(withoutSummary, map[string]bool{}, probes, measured)
	for _, capability := range statusCapabilities {
		if capability == "semantic_extraction.status" {
			continue
		}
		if !slices.ContainsFunc(problemsNaming(summaryProblems, capability), func(p string) bool {
			return strings.Contains(p, summarySnapshotsStore)
		}) {
			t.Errorf("RED: %s without %s passes its summary-on probes", capability, summarySnapshotsStore)
		}
	}

	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, capability := range statusCapabilities {
		for _, problem := range problemsNaming(green, capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}

// TestAnswerNarrationPostureStateReadsNothing pins the answer narration
// route's second wiring state: with NarrationPosture set, as cmd/core-api
// sets it, the route answers 200 from the posture function and reads no store
// in any graph or grant state, even with the stored summary on. Its declaration keeps status_fixed beside the
// status tables for this path; statusRouteProbes leaves the state out because
// an ordinary probe that reads nothing fails as one that drives nothing.
func TestAnswerNarrationPostureStateReadsNothing(t *testing.T) {
	base := []handlerProbe{{"answer_narration.status", "answer narration from the posture function", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return serve(ctx, wiredStatusHandlerState(sql, graph, true), "/api/v0/status/answer-narration", "")
	}}}
	variants := append(base, graphHitProbes(base)...)
	variants = append(variants, scopedGrantProbes(variants)...)
	for _, p := range variants {
		if _, reads := handlerUsed(p); reads != 0 {
			t.Errorf("%s issued %d reads; the posture function path must read no store", p.variant, reads)
		}
	}
	h := wiredStatusHandlerState(&audit.Recorder{}, &audit.GraphRecorder{}, true)
	if h.NarrationPosture == nil || h.Governance.Mode == "" {
		t.Fatal("wiredStatusHandlerState(second) must set NarrationPosture and Governance")
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v0/status/answer-narration", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("posture function path answered %d, want 200: the probe must drive the answer, not a refusal", response.Code)
	}
	if first := wiredStatusHandlerState(&audit.Recorder{}, &audit.GraphRecorder{}, false); first.NarrationPosture != nil || first.Governance.Mode != "" {
		t.Fatal("wiredStatusHandlerState(first) must leave NarrationPosture and Governance unset")
	}
}
