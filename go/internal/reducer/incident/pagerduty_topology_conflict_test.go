// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestPagerDutyRowsConflictMatrix pins the accumulator conflict rule: only
// two non-empty contradictory identity claims conflict; absence (missing
// key or empty string) and exempt volatile keys never do, while a
// type-mismatched pair still compares by value.
func TestPagerDutyRowsConflictMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a, b map[string]any
		want bool
	}{
		{"identical strings", map[string]any{"name": "x"}, map[string]any{"name": "x"}, false},
		{"differing strings", map[string]any{"name": "x"}, map[string]any{"name": "y"}, true},
		{"empty left is absence", map[string]any{"name": ""}, map[string]any{"name": "y"}, false},
		{"empty right is absence", map[string]any{"name": "x"}, map[string]any{"name": ""}, false},
		{"missing right key", map[string]any{"name": "x"}, map[string]any{}, false},
		{"exempt status differs", map[string]any{"status": "active"}, map[string]any{"status": "critical"}, false},
		{"string versus non-string differs", map[string]any{"name": "x"}, map[string]any{"name": 7}, true},
		{"non-string versus string differs", map[string]any{"name": 7}, map[string]any{"name": "x"}, true},
		{"equal non-strings", map[string]any{"name": 7}, map[string]any{"name": 7}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pagerdutyRowsConflict(tc.a, tc.b); got != tc.want {
				t.Fatalf("pagerdutyRowsConflict(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// TestAmbiguousPagerDutyEdgeGroupsBlankSourceStillGrouped proves a
// candidate edge without a source uid is still ambiguity-scanned: the
// materialized-source filter applies only to edges that name a source.
func TestAmbiguousPagerDutyEdgeGroupsBlankSourceStillGrouped(t *testing.T) {
	t.Parallel()

	tally := pagerdutyTopologyTally{}
	edges := []map[string]any{
		{"relationship_type": "ESCALATES_VIA", "source_uid": "", "target_label": "EscalationPolicy", "target_key": "pol-a"},
		{"relationship_type": "ESCALATES_VIA", "source_uid": "", "target_label": "EscalationPolicy", "target_key": "pol-b"},
		{"relationship_type": "ESCALATES_VIA", "source_uid": "ghost", "target_label": "EscalationPolicy", "target_key": "pol-a"},
		{"relationship_type": "ESCALATES_VIA", "source_uid": "ghost", "target_label": "EscalationPolicy", "target_key": "pol-b"},
	}
	got := ambiguousPagerDutyEdgeGroups(edges, map[string]map[string]any{}, &tally)
	if _, ok := got["|ESCALATES_VIA"]; !ok {
		t.Fatalf("blank-source group must be ambiguous, got %v", got)
	}
	if _, ok := got["ghost|ESCALATES_VIA"]; ok {
		t.Fatalf("unmaterialized source must not be scanned, got %v", got)
	}
}

// TestCleanPagerDutyDerivedPagesBlankTargetAndServiceFallback proves a
// blank triggered-rule target claims nothing, and an AFFECTS_SERVICE edge
// whose target node is absent falls back to the incident node's own
// service_id when deriving clean PAGES_SERVICE support.
func TestCleanPagerDutyDerivedPagesBlankTargetAndServiceFallback(t *testing.T) {
	t.Parallel()

	byUID := map[string]map[string]any{
		"inc-1": {"label": "Incident", "service_id": "P123"},
	}
	edges := []map[string]any{
		{"relationship_type": "TRIGGERED_BY_RULE", "source_uid": "inc-1", "target_key": ""},
		{"relationship_type": "TRIGGERED_BY_RULE", "source_uid": "inc-1", "target_key": "RuleA"},
		{"relationship_type": "AFFECTS_SERVICE", "source_uid": "inc-1", "target_key": "absent-service-uid"},
	}
	got := cleanPagerDutyDerivedPages(edges, byUID)
	if _, ok := got["RuleA|P123"]; !ok {
		t.Fatalf("clean page pair RuleA|P123 missing, got %v", got)
	}
	if len(got) != 1 {
		t.Fatalf("clean page pairs = %v, want exactly one", got)
	}
}

// TestExtractPagerDutyTopologyRowsExemptDifferenceBlanksStoredValue proves
// two distinct values for one exempt volatile key keep the node but claim
// no single stored value for that key.
func TestExtractPagerDutyTopologyRowsExemptDifferenceBlanksStoredValue(t *testing.T) {
	t.Parallel()

	second := pdServiceEnvelope()
	second.FactID = "f-svc-b"
	second.Payload = clonePayload(second.Payload)
	second.Payload["status"] = "maintenance"
	nodes, _, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), second})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	got := pdFindNodes(nodes, "PagerDutyService")
	if len(got) != 1 {
		t.Fatalf("exempt-only difference must keep one service node, got %v", got)
	}
	if got[0]["status"] != "" {
		t.Fatalf("divergent exempt status must claim no single value, got %v", got[0]["status"])
	}
}

// TestExtractPagerDutyTopologyRowsMergeKeepsSingleClaims proves the
// duplicate merge keeps a claim when only one side carries it: an empty
// exempt value never blanks a set one in either order, and
// source_fact_id keeps the first fact's provenance instead of blanking.
func TestExtractPagerDutyTopologyRowsMergeKeepsSingleClaims(t *testing.T) {
	t.Parallel()

	withStatus := func(factID, status string) facts.Envelope {
		env := pdServiceEnvelope()
		env.FactID = factID
		env.Payload = clonePayload(env.Payload)
		env.Payload["status"] = status
		return env
	}
	for _, factsIn := range [][]facts.Envelope{
		{withStatus("f-svc", "active"), withStatus("f-svc-b", "")},
		{withStatus("f-svc", ""), withStatus("f-svc-b", "active")},
	} {
		nodes, _, _, _, err := ExtractPagerDutyTopologyRows(nil, factsIn)
		if err != nil {
			t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
		}
		got := pdFindNodes(nodes, "PagerDutyService")
		if len(got) != 1 {
			t.Fatalf("convergent duplicates must keep one service node, got %v", got)
		}
		if got[0]["status"] != "active" {
			t.Fatalf("single status claim must survive the merge, got %v", got[0]["status"])
		}
		if got[0]["source_fact_id"] != "f-svc" {
			t.Fatalf("source_fact_id must keep first-fact provenance, got %v", got[0]["source_fact_id"])
		}
	}
}

// TestExtractPagerDutyTopologyRowsConflictAddsNoCandidateEdges proves a
// conflicting (and an already-conflicted) service fact contributes no
// candidate edges at all: the finalize skip tally counts only the first
// fact's edge, dropped once its source node conflicts away.
func TestExtractPagerDutyTopologyRowsConflictAddsNoCandidateEdges(t *testing.T) {
	t.Parallel()

	second := pdServiceEnvelope()
	second.FactID = "f-svc-b"
	second.Payload = clonePayload(second.Payload)
	second.Payload["name"] = "Renamed API"
	third := pdServiceEnvelope()
	third.FactID = "f-svc-c"
	nodes, edges, tally, _, err := ExtractPagerDutyTopologyRows(nil,
		[]facts.Envelope{pdServiceEnvelope(), second, third, pdPolicyEnvelope()})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindNodes(nodes, "PagerDutyService"); len(got) != 0 {
		t.Fatalf("conflicting service identity must drop the node, got %v", got)
	}
	if got := pdFindEdges(edges, "ESCALATES_VIA"); len(got) != 0 {
		t.Fatalf("conflicting service must emit no ESCALATES_VIA, got %v", got)
	}
	if tally.skipped != 1 {
		t.Fatalf("only the first fact's edge may be finalize-skipped, skipped = %d", tally.skipped)
	}
}
