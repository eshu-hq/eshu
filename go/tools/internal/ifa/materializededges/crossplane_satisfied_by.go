// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"

	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// crossplaneSatisfiedByFamily is the materialized-edge family key this guard
// asserts (#6228), matching the key registered in
// cypher.singleTypeMaterializedEdgeFamilies and the domain
// `eshu-ifa assert-edges -domain <family>` addresses.
const crossplaneSatisfiedByFamily = "crossplane_satisfied_by"

// crossplaneSatisfiedByRelationshipTypes is the writer's closed relationship
// vocabulary: SATISFIED_BY (K8sResource -> CrossplaneXRD) and IMPLEMENTS
// (CrossplaneComposition -> CrossplaneXRD, issue #13461).
var crossplaneSatisfiedByRelationshipTypes = map[string]struct{}{
	"SATISFIED_BY": {},
	"IMPLEMENTS":   {},
}

// crossplaneSatisfiedByResolutionModes is the writer's closed set of
// resolution modes: group_claim_kind (Claim -> XRD), group_composite_kind
// (direct XR -> XRD, issue #12641), and composition_composite_ref
// (Composition -> XRD, issue #13461).
var crossplaneSatisfiedByResolutionModes = map[string]struct{}{
	"group_claim_kind":          {},
	"group_composite_kind":      {},
	"composition_composite_ref": {},
}

// crossplaneSatisfiedByExpectedEdgesRelPath is the family's hand-derived
// expected-edge fixture, repoRoot-anchored.
const crossplaneSatisfiedByExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/crossplanesatisfiedby/ifa-crossplane-satisfied-by-family-expected-edges.json"

// crossplaneSatisfiedByExpectedEdgesPath joins repoRoot onto the family's
// expected-edge fixture.
func crossplaneSatisfiedByExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, crossplaneSatisfiedByExpectedEdgesRelPath)
}

// resolveCrossplaneSatisfiedByMaterializedEdges is crossplane_satisfied_by's
// named vacuity guard (#6228).
//
// The family's extractor already emits exactly the rows the write template
// UNWINDs, so the rows-to-edges mapping is one-for-one with no routing
// predicate to reproduce. What the fixture proves instead is the extractor's
// join behaviour: two claims resolve against one XRD by exact (group, kind)
// equality — across apiVersion segments and across the claims/platform scope
// split — and a direct Composite Resource resolves against the
// claim_kind-less XRD by its composite kind (issue #12641), while a claim
// matching two XRDs (ambiguous), a claim matching none, a core-group claim
// with no group segment, and a tombstoned claim each resolve to nothing
// rather than to a fabricated edge. Every row's resolution mode must be in
// the closed set, and the expected-edge fixture pins each edge's mode.
//
// The extractor takes the flat envelope list directly (no fact-kind
// partition step to reproduce — its only filter is the content_entity kind
// plus the tombstone skip, both read off the envelope itself), and it
// cannot quarantine: malformed content rows simply fail candidate
// construction and resolve to nothing. A zero-row result is fatal here for
// the same reason as every sibling guard: a fixture that stopped decoding
// against the content_entity contract cannot prove the set it names.
func resolveCrossplaneSatisfiedByMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, crossplaneSatisfiedByFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}

	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	rows, _, err := crossplane.ExtractCrossplaneSatisfiedByEdgeRows(odu.Facts)
	if err != nil {
		return false, fmt.Sprintf("odù %q: ExtractCrossplaneSatisfiedByEdgeRows failed: %v", odu.Name, err)
	}
	if len(rows) == 0 {
		return false, fmt.Sprintf("odù %q: ExtractCrossplaneSatisfiedByEdgeRows produced zero SATISFIED_BY rows; this fixture cannot prove anything", odu.Name)
	}
	for index, row := range rows {
		if got := anyToStringValue(row["rel_type"]); got == "" {
			return false, fmt.Sprintf("odù %q: row %d carries empty rel_type", odu.Name, index)
		} else if _, known := crossplaneSatisfiedByRelationshipTypes[got]; !known {
			return false, fmt.Sprintf("odù %q: row %d carries rel_type %q, want SATISFIED_BY or IMPLEMENTS (the writer's closed vocabulary)", odu.Name, index, got)
		}
		got := anyToStringValue(row["resolution_mode"])
		if _, known := crossplaneSatisfiedByResolutionModes[got]; !known {
			return false, fmt.Sprintf("odù %q: row %d carries resolution_mode %q, want group_claim_kind, group_composite_kind, or composition_composite_ref (the writer's closed mode set)", odu.Name, index, got)
		}
	}

	actual := crossplaneSatisfiedByRowsToExpectedEdges(rows)
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, crossplaneSatisfiedByFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: ExtractCrossplaneSatisfiedByEdgeRows reproduces the expected %d-edge SATISFIED_BY set exactly across all %d registry type(s) and %d fact envelope(s); the ambiguous, unmatched, core-group and tombstoned candidates produced no spurious rows",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

// crossplaneSatisfiedByRowsToExpectedEdges converts the extractor's rows
// one-for-one into the edge identity the write template MERGEs.
//
// claim_uid and xrd_uid are the :K8sResource and :CrossplaneXRD uids the
// template's two MATCH clauses bind, so they are the edge's source and
// target identity. resolution_mode, claim_group and claim_kind are SET
// after the MERGE — deliberately outside the relationship key — and are
// asserted here as mutable pins so a stale join decision cannot pass on
// edge identity alone. scope_id, generation_id and evidence_source are
// stamped by the WRITER from its own arguments rather than carried on the
// extractor's rows, so they are outside what this guard can or should
// assert. The live assert reads only fixture-declared property keys off
// each rel, so extra live props never collide with these pins.
func crossplaneSatisfiedByRowsToExpectedEdges(rows []map[string]any) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(rows))
	for _, row := range rows {
		edge := ExpectedEdge{
			RelationshipType: anyToStringValue(row["rel_type"]),
			SourceEntityID:   anyToStringValue(row["claim_uid"]),
			TargetEntityID:   anyToStringValue(row["xrd_uid"]),
			Properties: map[string]string{
				"resolution_mode": anyToStringValue(row["resolution_mode"]),
				"claim_group":     anyToStringValue(row["claim_group"]),
				"claim_kind":      anyToStringValue(row["claim_kind"]),
			},
		}
		edges = append(edges, edge)
	}
	return edges
}
