// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"sort"
	"strings"
	"testing"
)

// TestStrictRequestPacketRenderTreeExact pins the closed property set
// of every struct-shaped level of the InvestigationEvidencePacket
// component (#11766 review, PR #12278). The render route
// (cli/support/packet/render/handler.go:84 decodeBody) strict-decodes
// the request packet into packet.InvestigationEvidencePacket, so the
// component the request schema $refs must declare
// additionalProperties:false at every level with exactly the decoded
// struct fields (querycontract/packet/envelope.go layer types,
// querycontract TruthEnvelope/TruthFreshness/FreshnessNextCheck/
// TruthOmission, querycontract/evidence EvidenceCitationHandle).
// Removing one nested marker or drifting one property set fails here
// and in TestStrictRequestNestedObjectsClosed. Map interiors
// (identity.subject map[string]string, missing-hop next_check
// map[string]any) carry no properties map and stay open by design.
func TestStrictRequestPacketRenderTreeExact(t *testing.T) {
	t.Parallel()

	_, schemas := loadSpecPaths(t)
	packet, ok := schemas["InvestigationEvidencePacket"].(map[string]any)
	if !ok {
		t.Fatal("spec components.schemas has no InvestigationEvidencePacket")
	}

	// exactClosed requires node to be a closed object whose property
	// set is exactly keys.
	exactClosed := func(t *testing.T, node map[string]any, where string, keys ...string) map[string]any {
		t.Helper()
		if node["additionalProperties"] != false {
			t.Errorf("%s additionalProperties = %#v, want false (render handler strict-decodes the packet tree)",
				where, node["additionalProperties"])
		}
		props, ok := node["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: object schema has no properties", where)
		}
		want := make(map[string]bool, len(keys))
		for _, key := range keys {
			want[key] = true
			if _, ok := props[key]; !ok {
				t.Errorf("%s: missing property %q (decoded struct field)", where, key)
			}
		}
		var extra []string
		for key := range props {
			if !want[key] {
				extra = append(extra, key)
			}
		}
		if len(extra) > 0 {
			sort.Strings(extra)
			t.Errorf("%s: phantom properties %s not accepted by the decoded struct", where, strings.Join(extra, ", "))
		}
		return props
	}

	child := func(t *testing.T, props map[string]any, key, where string) map[string]any {
		t.Helper()
		return lane4Child(t, props, key, where)
	}
	items := func(t *testing.T, props map[string]any, key, where string) map[string]any {
		t.Helper()
		return lane4Child(t, child(t, props, key, where), "items", where+"."+key)
	}

	// Owner: packet.InvestigationEvidencePacket (envelope.go).
	top := exactClosed(t, packet, "packet",
		"schema", "packet_id", "identity", "refusal", "truth", "freshness",
		"answer", "source_facts", "reducer_decisions", "graph_answers",
		"citations", "missing_evidence", "semantic_observations",
		"reproduce", "bounds", "redaction", "validation", "limitations", "pagination")

	// Owner: packet.PacketIdentity.
	exactClosed(t, child(t, top, "identity", "packet"), "packet.identity",
		"family", "subject", "question", "generation", "profile", "backend", "basis")

	// Owner: querycontract.TruthEnvelope and its nested layers.
	truth := exactClosed(t, child(t, top, "truth", "packet"), "packet.truth",
		"level", "capability", "profile", "basis", "backend", "freshness",
		"reason", "truncated", "omissions")
	exactClosed(t, child(t, truth, "freshness", "packet.truth"), "packet.truth.freshness",
		"state", "observed_at", "detail", "cause", "next_check")
	exactClosed(t, items(t, truth, "omissions", "packet.truth"), "packet.truth.omissions[]",
		"section", "detail", "total")

	// Owner: querycontract.TruthFreshness (top-level copy).
	freshness := exactClosed(t, child(t, top, "freshness", "packet"), "packet.freshness",
		"state", "observed_at", "detail", "cause", "next_check")
	// Owner: querycontract.FreshnessNextCheck; params is a bounded
	// map[string]string and stays a named map interior.
	exactClosed(t, child(t, freshness, "next_check", "packet.freshness"), "packet.freshness.next_check",
		"tool", "route", "reason", "params")

	// Owner: packet.PacketAnswer.
	exactClosed(t, child(t, top, "answer", "packet"), "packet.answer",
		"truth_class", "summary", "supported", "partial", "limitations", "unsupported_reasons")

	// Owner: packet.PacketSourceFact plus its citation handle
	// (evidence.EvidenceCitationHandle, nine fields with confidence).
	fact := exactClosed(t, items(t, top, "source_facts", "packet"), "packet.source_facts[]",
		"fact_id", "stable_key", "evidence_family", "collector_kind",
		"generation", "subject", "summary", "citation")
	exactClosed(t, child(t, fact, "citation", "packet.source_facts[]"), "packet.source_facts[].citation",
		"kind", "repo_id", "relative_path", "entity_id", "evidence_family",
		"reason", "start_line", "end_line", "confidence")

	// Owner: packet.PacketReducerDecision.
	exactClosed(t, items(t, top, "reducer_decisions", "packet"), "packet.reducer_decisions[]",
		"domain", "subject", "state", "target", "reason", "generation", "source_fact_ids")

	// Owner: packet.PacketGraphAnswer.
	exactClosed(t, items(t, top, "graph_answers", "packet"), "packet.graph_answers[]",
		"relationship", "from", "to", "hop", "present", "truth_class", "source_fact_ids")

	// Owner: evidence.EvidenceCitationHandle.
	exactClosed(t, items(t, top, "citations", "packet"), "packet.citations[]",
		"kind", "repo_id", "relative_path", "entity_id", "evidence_family",
		"reason", "start_line", "end_line", "confidence")

	// Owner: packet.PacketMissingHop; next_check is map[string]any.
	exactClosed(t, items(t, top, "missing_evidence", "packet"), "packet.missing_evidence[]",
		"hop", "reason", "next_check")

	// Owner: packet.PacketSemanticObservation.
	exactClosed(t, items(t, top, "semantic_observations", "packet"), "packet.semantic_observations[]",
		"label", "provider", "observation", "confidence", "source_fact_ids")

	// Owner: packet.PacketReproduceStep.
	exactClosed(t, items(t, top, "reproduce", "packet"), "packet.reproduce[]",
		"description", "route", "tool", "command")

	// Owner: packet.PacketBounds.
	exactClosed(t, child(t, top, "bounds", "packet"), "packet.bounds",
		"max_source_facts", "max_reducer_decisions", "max_graph_answers",
		"max_citations", "max_semantic_observations", "max_missing_evidence",
		"truncated", "truncated_layers")

	// Owner: packet.PacketRedaction.
	exactClosed(t, child(t, top, "redaction", "packet"), "packet.redaction",
		"profile", "version", "applied_rules", "replaced_fields")

	// Owner: packet.PacketValidation and PacketValidationCheck.
	validation := exactClosed(t, child(t, top, "validation", "packet"), "packet.validation",
		"status", "checks")
	exactClosed(t, items(t, validation, "checks", "packet.validation"), "packet.validation.checks[]",
		"id", "ok")
}
