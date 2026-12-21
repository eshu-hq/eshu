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

// documentationEvidenceHandlerProbes drives the documentation evidence family
// (documentation_evidence_packet.read,
// documentation_evidence_packet.freshness, documentation_findings.aggregate)
// through the production-wired DocumentationHandler (#11212). The aggregate
// capability serves both the count and inventory routes, so each is driven.
func documentationEvidenceHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			return serve(ctx, wiredDocumentationHandler(sql), target, "")
		}}
	}
	const (
		packet    = "documentation_evidence_packet.read"
		freshness = "documentation_evidence_packet.freshness"
		aggregate = "documentation_findings.aggregate"
		filters   = "scope_id=scope:a&finding_type=missing&source_id=src&document_id=doc:a" +
			"&status=open&truth_level=exact&freshness_state=fresh"
	)
	return []handlerProbe{
		get(packet, "by finding", "/api/v0/documentation/findings/finding:f/evidence-packet"),
		get(freshness, "by packet", "/api/v0/documentation/evidence-packets/packet:p/freshness"),
		get(freshness, "by packet, saved version",
			"/api/v0/documentation/evidence-packets/packet:p/freshness?packet_version=v1"),
		get(aggregate, "count by scope", "/api/v0/documentation/findings/count?scope_id=scope:a"),
		get(aggregate, "count, every filter", "/api/v0/documentation/findings/count?"+filters),
		get(aggregate, "inventory by status",
			"/api/v0/documentation/findings/inventory?group_by=status&scope_id=scope:a&limit=10"),
		get(aggregate, "inventory by finding type, every filter, later page",
			"/api/v0/documentation/findings/inventory?group_by=finding_type&limit=10&offset=5&"+filters),
	}
}

// TestDocumentationEvidenceHandlerProbesCatchUndeclaredRead is the seeded
// RED/GREEN pair for the documentation evidence family (#11212). RED: each
// capability fails a planted declaration missing fact_records_collector.
// GREEN: the matrix declarations pass the family probes as measured.
func TestDocumentationEvidenceHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := documentationEvidenceHandlerProbes()
	measured := measureProbes(probes)
	capabilities := []string{
		"documentation_evidence_packet.read",
		"documentation_evidence_packet.freshness",
		"documentation_findings.aggregate",
	}
	for _, capability := range capabilities {
		planted := map[string][]string{}
		for capID, stores := range declared {
			planted[capID] = stores
		}
		planted[capability] = withoutStore(declared[capability], audit.StoreFactRecordsCollector)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), capability), func(p string) bool {
			return strings.Contains(p, audit.StoreFactRecordsCollector)
		}) {
			t.Errorf("RED: %s without %s passes its probes", capability, audit.StoreFactRecordsCollector)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, capability := range capabilities {
		for _, problem := range problemsNaming(green, capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
