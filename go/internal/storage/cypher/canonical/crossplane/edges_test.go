// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"strings"
	"testing"
)

func testRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		suffix := string(rune('a' + i))
		rows = append(rows, map[string]any{
			"claim_uid":       "content-entity:claim-" + suffix,
			"xrd_uid":         "content-entity:xrd-" + suffix,
			"rel_type":        "SATISFIED_BY",
			"resolution_mode": "group_claim_kind",
			"claim_group":     "database.example.org",
			"claim_kind":      "PostgreSQLInstance",
		})
	}
	return rows
}

func TestBuildUpsertPartsEmptyRowsIsNil(t *testing.T) {
	t.Parallel()

	parts, err := BuildUpsertParts(nil, "scope-1", "gen-1", EvidenceSource, 0)
	if err != nil {
		t.Fatalf("BuildUpsertParts(nil) error = %v", err)
	}
	if parts != nil {
		t.Fatalf("BuildUpsertParts(nil) = %d parts, want nil", len(parts))
	}
}

func TestBuildUpsertPartsUsesStaticRelTypeMatchMatchMerge(t *testing.T) {
	t.Parallel()

	parts, err := BuildUpsertParts(testRows(1), "scope-1", "gen-1", EvidenceSource, 0)
	if err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	if len(parts) != 1 {
		t.Fatalf("len(parts) = %d, want 1", len(parts))
	}
	cypher := parts[0].Cypher
	if !strings.Contains(cypher, "UNWIND $rows AS row") {
		t.Fatalf("cypher missing UNWIND batch shape:\n%s", cypher)
	}
	// Two MATCHes before the MERGE guarantee a missing endpoint is a no-op,
	// never a fabricated node.
	if !strings.Contains(cypher, "MATCH (claim:K8sResource {uid: row.claim_uid})") {
		t.Fatalf("cypher must MATCH the claim by uid:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MATCH (xrd:CrossplaneXRD {uid: row.xrd_uid})") {
		t.Fatalf("cypher must MATCH the XRD by uid:\n%s", cypher)
	}
	if strings.Contains(cypher, "MERGE (claim:K8sResource") || strings.Contains(cypher, "MERGE (xrd:CrossplaneXRD") {
		t.Fatalf("cypher must not MERGE (fabricate) endpoint nodes:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MERGE (claim)-[rel:SATISFIED_BY]->(xrd)") {
		t.Fatalf("edge MERGE must use the static SATISFIED_BY relationship type:\n%s", cypher)
	}
	if strings.Contains(cypher, "{rel_type: row.rel_type}") {
		t.Fatalf("rel_type must not live inside MERGE identity:\n%s", cypher)
	}
	if parts[0].IsRetract {
		t.Fatal("upsert part must not set IsRetract")
	}
}

func TestBuildUpsertPartsBatchesRows(t *testing.T) {
	t.Parallel()

	parts, err := BuildUpsertParts(testRows(5), "scope-1", "gen-1", EvidenceSource, 2)
	if err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("len(parts) = %d, want 3 batched parts", len(parts))
	}
	wantSizes := []int{2, 2, 1}
	for i, part := range parts {
		rows, ok := part.Parameters["rows"].([]map[string]any)
		if !ok {
			t.Fatalf("part[%d] rows parameter type = %T, want []map[string]any", i, part.Parameters["rows"])
		}
		if len(rows) != wantSizes[i] {
			t.Fatalf("part[%d] rows = %d, want %d", i, len(rows), wantSizes[i])
		}
	}
}

func TestBuildUpsertPartsAnnotatesScopeGenerationEvidence(t *testing.T) {
	t.Parallel()

	parts, err := BuildUpsertParts(testRows(1), "scope-1", "gen-1", EvidenceSource, 0)
	if err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	rows, ok := parts[0].Parameters["rows"].([]map[string]any)
	if !ok {
		t.Fatalf("rows parameter type = %T, want []map[string]any", parts[0].Parameters["rows"])
	}
	if got := rows[0]["scope_id"]; got != "scope-1" {
		t.Fatalf("scope_id = %v, want scope-1 (injected for scope-scoped retract)", got)
	}
	if got := rows[0]["generation_id"]; got != "gen-1" {
		t.Fatalf("generation_id = %v, want gen-1", got)
	}
	if got := rows[0]["evidence_source"]; got != EvidenceSource {
		t.Fatalf("evidence_source = %v, want %v", got, EvidenceSource)
	}
	if got := parts[0].Parameters[phaseKey]; got != Phase {
		t.Fatalf("phase metadata = %v, want %v", got, Phase)
	}
	if got := parts[0].Parameters[entityLabelKey]; got != EdgeLabel {
		t.Fatalf("entity label metadata = %v, want %v", got, EdgeLabel)
	}
	cypher := parts[0].Cypher
	for _, want := range []string{
		"rel.scope_id = row.scope_id",
		"rel.generation_id = row.generation_id",
		"rel.evidence_source = row.evidence_source",
		"rel.resolution_mode = row.resolution_mode",
		"rel.claim_group = row.claim_group",
		"rel.claim_kind = row.claim_kind",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher must persist %q:\n%s", want, cypher)
		}
	}
}

func TestBuildUpsertPartsDoesNotMutateInput(t *testing.T) {
	t.Parallel()

	rows := testRows(2)
	if _, err := BuildUpsertParts(rows, "scope-1", "gen-1", EvidenceSource, 0); err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	for i, row := range rows {
		for _, key := range []string{"scope_id", "generation_id", "evidence_source"} {
			if _, ok := row[key]; ok {
				t.Fatalf("input row[%d] gained key %q; the builder must clone", i, key)
			}
		}
	}
}

func TestBuildUpsertPartsPartitionsImplementsAndRejectsUnknownRelType(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{
			"claim_uid":       "content-entity:claim-a",
			"xrd_uid":         "content-entity:xrd-a",
			"rel_type":        "SATISFIED_BY",
			"resolution_mode": "group_claim_kind",
			"claim_group":     "database.example.org",
			"claim_kind":      "PostgreSQL",
		},
		{
			"claim_uid":       "content-entity:comp-a",
			"xrd_uid":         "content-entity:xrd-a",
			"rel_type":        "IMPLEMENTS",
			"resolution_mode": "composition_composite_ref",
			"claim_group":     "database.example.org",
			"claim_kind":      "XPostgreSQL",
		},
	}
	parts, err := BuildUpsertParts(rows, "scope-1", "gen-1", EvidenceSource, 0)
	if err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("len(parts) = %d, want 2 (SATISFIED_BY + IMPLEMENTS)", len(parts))
	}
	if parts[0].Cypher != SatisfiedByEdgeUpsertCypher || parts[0].Parameters[entityLabelKey] != EdgeLabel {
		t.Fatalf("parts[0] = %#v, want SatisfiedByEdgeUpsertCypher / SATISFIED_BY", parts[0])
	}
	if parts[1].Cypher != CompositionImplementsEdgeUpsertCypher || parts[1].Parameters[entityLabelKey] != ImplementsEdgeLabel {
		t.Fatalf("parts[1] = %#v, want CompositionImplementsEdgeUpsertCypher / IMPLEMENTS", parts[1])
	}

	if _, err := BuildUpsertParts([]map[string]any{{
		"claim_uid": "a", "xrd_uid": "b", "rel_type": "UNKNOWN_REL",
	}}, "scope-1", "gen-1", EvidenceSource, 0); err == nil {
		t.Fatal("BuildUpsertParts accepted unknown rel_type, want fail-closed error")
	}
}

func TestBuildRetractPartsScopesByEvidenceSource(t *testing.T) {
	t.Parallel()

	parts := BuildRetractParts([]string{"scope-1"}, "gen-1", EvidenceSource)
	if len(parts) != 2 {
		t.Fatalf("len(parts) = %d, want 2 (K8sResource + CrossplaneComposition retracts)", len(parts))
	}
	wantPatterns := []string{
		"MATCH (:K8sResource)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)",
		"MATCH (:CrossplaneComposition)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)",
	}
	for i, part := range parts {
		if !part.IsRetract {
			t.Fatalf("parts[%d] must set IsRetract", i)
		}
		cypher := part.Cypher
		if !strings.Contains(cypher, wantPatterns[i]) {
			t.Fatalf("parts[%d] retract missing %q:\n%s", i, wantPatterns[i], cypher)
		}
		if !strings.Contains(cypher, "rel.scope_id IN $scope_ids") {
			t.Fatalf("parts[%d] retract must filter by edge scope_id:\n%s", i, cypher)
		}
		if !strings.Contains(cypher, "rel.evidence_source = $evidence_source") {
			t.Fatalf("parts[%d] retract must be scoped to evidence_source:\n%s", i, cypher)
		}
		if !strings.Contains(cypher, "DELETE rel") {
			t.Fatalf("parts[%d] retract must DELETE only the edge:\n%s", i, cypher)
		}
		if strings.Contains(cypher, "DETACH DELETE") {
			t.Fatalf("parts[%d] retract must not delete endpoint nodes:\n%s", i, cypher)
		}
		if got := part.Parameters["scope_ids"]; !equalStrings(got, []string{"scope-1"}) {
			t.Fatalf("parts[%d] scope_ids = %#v, want [scope-1]", i, got)
		}
		if got := part.Parameters["evidence_source"]; got != EvidenceSource {
			t.Fatalf("parts[%d] evidence_source = %v, want %v", i, got, EvidenceSource)
		}
	}
}

func equalStrings(got any, want []string) bool {
	gotSlice, ok := got.([]string)
	if !ok || len(gotSlice) != len(want) {
		return false
	}
	for i := range want {
		if gotSlice[i] != want[i] {
			return false
		}
	}
	return true
}

func TestMaterializedEdgeTypesListsSatisfiedBy(t *testing.T) {
	t.Parallel()

	got := MaterializedEdgeTypes()
	reason, ok := got["SATISFIED_BY"]
	if !ok {
		t.Fatal(`MaterializedEdgeTypes() missing "SATISFIED_BY"`)
	}
	if reason == "" {
		t.Error("SATISFIED_BY reason is empty, want a real reason")
	}
}

func TestMaterializedEdgeTypesReturnsDefensiveCopy(t *testing.T) {
	t.Parallel()

	got := MaterializedEdgeTypes()
	got["SATISFIED_BY"] = "mutated"
	if again := MaterializedEdgeTypes(); again["SATISFIED_BY"] == "mutated" {
		t.Fatal("MaterializedEdgeTypes returned shared state; callers must not mutate package state")
	}
}

// TestMaterializedEdgeTypesReasonNamesBothJoinIdentities pins the reason the
// IFA coverage report shows for SATISFIED_BY: the writer persists edges from a
// Claim (spec.claimNames.kind) and from a direct Composite Resource
// (spec.names.kind), issue #12641, and the reason must say both.
func TestMaterializedEdgeTypesReasonNamesBothJoinIdentities(t *testing.T) {
	t.Parallel()

	reason := MaterializedEdgeTypes()["SATISFIED_BY"]
	for _, want := range []string{"Claim", "Composite Resource", "spec.claimNames.kind", "spec.names.kind"} {
		if !strings.Contains(reason, want) {
			t.Errorf("SATISFIED_BY reason %q does not mention %q", reason, want)
		}
	}
}

// TestBuildUpsertPartsCarriesCompositeKindRowsThrough proves a direct
// Composite Resource edge row keeps its group_composite_kind mode and its
// XRD composite kind in the batch the write persists, rather than being
// normalized to the Claim mode.
func TestBuildUpsertPartsCarriesCompositeKindRowsThrough(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{{
		"claim_uid":       "content-entity:xr-a",
		"xrd_uid":         "content-entity:xrd-a",
		"rel_type":        "SATISFIED_BY",
		"resolution_mode": "group_composite_kind",
		"claim_group":     "platform.example.org",
		"claim_kind":      "XClusterScoped",
	}}
	parts, err := BuildUpsertParts(rows, "scope-1", "gen-1", EvidenceSource, 0)
	if err != nil {
		t.Fatalf("BuildUpsertParts() error = %v", err)
	}
	if len(parts) != 1 {
		t.Fatalf("len(parts) = %d, want 1", len(parts))
	}
	got, ok := parts[0].Parameters["rows"].([]map[string]any)
	if !ok || len(got) != 1 {
		t.Fatalf("rows parameter = %#v, want one row", parts[0].Parameters["rows"])
	}
	if got[0]["resolution_mode"] != "group_composite_kind" || got[0]["claim_kind"] != "XClusterScoped" {
		t.Fatalf("row = %#v, want group_composite_kind / XClusterScoped carried through", got[0])
	}
}
