// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// statusRouteProbe names one route of a status capability the StatusHandler
// serves. postureOnly marks a route that answers from the narration posture
// function, with no store read, once NarrationPosture is set: its probe skips
// the second wiring state, because an ordinary probe that reads nothing fails
// as one that drives nothing. statusHandlerProbes drives it with the stored
// summary on and no posture function instead,
// TestAnswerNarrationPostureStateReadsNothing pins the second state, and the
// tool replay sends both.
type statusRouteProbe struct {
	capability, variant, target string
	postureOnly                 bool
}

// statusRouteProbes lists every route the StatusHandler mounts for a matrix
// capability. Each route reads the persisted status snapshot through the
// status reader (the queue, claim, collector, projection, workflow and
// freshness tables a status.RawSnapshot is built from), so every capability
// declares the read_table tokens of the tables its route reads; status_fixed
// would hide them. With the stored summary on, every route but the semantic
// extraction route also reads status_summary_snapshots. The index routes add
// the graph repository count and, for a found repository, the retirement
// store; the hosted readiness route adds the graph repository readback; the
// governance route adds the governance audit summary over the writer *sql.DB;
// the semantic extraction route reads only the semantic extraction jobs. The ingester routes take the one known
// ingester name, since any other answers 404 before a read.
var statusRouteProbes = []statusRouteProbe{
	{"operations.status", "operations board", "/api/v0/status/operations", false},
	{"operations.pipeline_status", "pipeline report", "/api/v0/status/pipeline", false},
	{"operations.operator_control_plane_status", "operator control plane", "/api/v0/status/operator-control-plane", false},
	{"operations.freshness_causality_status", "freshness causality", "/api/v0/status/freshness-causality", false},
	{"operations.collector_status", "status collectors route", "/api/v0/status/collectors", false},
	{"operations.collector_status", "collectors route", "/api/v0/collectors", false},
	{"operations.ingester_status", "status ingester route", "/api/v0/status/ingesters/repository", false},
	{"operations.ingester_status", "ingester route", "/api/v0/ingesters/repository", false},
	{"operations.index_status", "status index route", "/api/v0/status/index", false},
	{"operations.index_status", "index-status route", "/api/v0/index-status", false},
	{"operations.hosted_readiness_status", "hosted readiness", "/api/v0/status/hosted-readiness", false},
	{"operations.collector_readiness_status", "status collector readiness route", "/api/v0/status/collector-readiness", false},
	{"operations.collector_readiness_status", "collector readiness route", "/api/v0/collector-readiness", false},
	{"hosted_governance.status", "governance status", "/api/v0/status/governance", false},
	{"semantic_extraction.status", "semantic extraction status", "/api/v0/status/semantic-extraction", false},
	{"answer_narration.status", "answer narration from the status snapshot", "/api/v0/status/answer-narration", true},
}

// statusHandlerProbes is the handlerProbeFamilies entry of the status
// capabilities: every statusRouteProbes route in each StatusHandler wiring
// state (the second sets Governance and NarrationPosture and turns the stored
// status summary on, which adds the status_summary_snapshots read), the answer
// narration route with the summary on and no posture function, and the live
// evidence bundle route in both states, which the evidence handler serves
// from the same status reader plus the graph.
func statusHandlerProbes() []handlerProbe {
	var out []handlerProbe
	for _, p := range statusRouteProbes {
		for _, second := range []bool{false, true} {
			if second && p.postureOnly {
				continue
			}
			suffix := ""
			if second {
				suffix = secondWiringSuffix
			}
			out = append(out, handlerProbe{p.capability, p.variant + suffix, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				return serve(ctx, wiredStatusHandlerState(sql, graph, second), p.target, "")
			}})
		}
	}
	out = append(out, handlerProbe{"answer_narration.status", "answer narration from the stored summary", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return serve(ctx, wiredStatusHandlerWith(sql, graph, statusWiring{summary: true}), "/api/v0/status/answer-narration", "")
	}})
	for _, second := range []bool{false, true} {
		suffix := ""
		if second {
			suffix = secondWiringSuffix
		}
		out = append(out, handlerProbe{"operations.evidence_bundle_live", "live evidence bundle" + suffix, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredEvidenceHandlerState(sql, graph, second), "/api/v0/evidence/bundle", "")
		}})
	}
	return out
}
