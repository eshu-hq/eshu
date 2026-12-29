// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

const crossplaneCompositeEdgeSource = "k8s:xr-cluster-scoped"

func crossplaneSatisfiedByOduForTest(t *testing.T) ifa.Odu {
	t.Helper()
	odu, ok := ifa.CatalogByName()[ifa.CrossplaneSatisfiedByFamilyOduName]
	if !ok {
		t.Fatalf("Odù %q is not in ifa.Catalog()", ifa.CrossplaneSatisfiedByFamilyOduName)
	}
	return odu
}

// TestCrossplaneSatisfiedByGuardAcceptsBothResolutionModes proves the guard
// passes on the committed fixture, which carries one claim-kind edge pair and
// one composite-kind edge (issue #12641). Passing means the composite-kind
// row was inside the closed mode set, not rejected as an unknown mode.
func TestCrossplaneSatisfiedByGuardAcceptsBothResolutionModes(t *testing.T) {
	t.Parallel()

	ok, detail := resolveCrossplaneSatisfiedByMaterializedEdges(
		crossplaneSatisfiedByOduForTest(t),
		crossplaneSatisfiedByExpectedEdgesPath(repoRootDir(t)),
	)
	if !ok {
		t.Fatalf("guard rejected the committed fixture: %s", detail)
	}
	if !strings.Contains(detail, "4-edge") {
		t.Fatalf("detail = %q, want the 4-edge SATISFIED_BY/IMPLEMENTS set (two claim-kind, one composite-kind, one composition-implements)", detail)
	}
}

// TestCrossplaneSatisfiedByResolutionModesAreExactlyTheWritersThree pins the
// closed set. A fourth mode must be added here deliberately, with a fixture
// edge that carries it.
func TestCrossplaneSatisfiedByResolutionModesAreExactlyTheWritersThree(t *testing.T) {
	t.Parallel()

	want := map[string]struct{}{
		"group_claim_kind":          {},
		"group_composite_kind":      {},
		"composition_composite_ref": {},
	}
	if len(crossplaneSatisfiedByResolutionModes) != len(want) {
		t.Fatalf("modes = %v, want %v", crossplaneSatisfiedByResolutionModes, want)
	}
	for mode := range want {
		if _, ok := crossplaneSatisfiedByResolutionModes[mode]; !ok {
			t.Fatalf("mode %q missing from the closed set %v", mode, crossplaneSatisfiedByResolutionModes)
		}
	}
}

// TestCrossplaneSatisfiedByGuardPinsEachEdgesResolutionMode proves the
// expected-edge fixture, not the closed set alone, holds each edge to its
// mode: relabeling the composite-kind edge as a claim-kind edge must red,
// otherwise a Claim silently resolving through the composite-kind join would
// stay green.
func TestCrossplaneSatisfiedByGuardPinsEachEdgesResolutionMode(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(crossplaneSatisfiedByExpectedEdgesPath(repoRootDir(t)))
	if err != nil {
		t.Fatalf("read expected edges: %v", err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode expected edges: %v", err)
	}
	relabeled := false
	for _, edge := range fixture["edges"].([]any) {
		row := edge.(map[string]any)
		if row["source_entity_id"] != crossplaneCompositeEdgeSource {
			continue
		}
		row["properties"].(map[string]any)["resolution_mode"] = "group_claim_kind"
		relabeled = true
	}
	if !relabeled {
		t.Fatalf("fixture has no edge from %q; the composite-kind case is gone", crossplaneCompositeEdgeSource)
	}
	mutated, err := json.Marshal(fixture)
	if err != nil {
		t.Fatalf("encode mutated fixture: %v", err)
	}
	path := filepath.Join(t.TempDir(), "mutated-expected-edges.json")
	if err := os.WriteFile(path, mutated, 0o600); err != nil {
		t.Fatalf("write mutated fixture: %v", err)
	}

	ok, detail := resolveCrossplaneSatisfiedByMaterializedEdges(crossplaneSatisfiedByOduForTest(t), path)
	if ok {
		t.Fatalf("guard accepted a fixture that labels the composite-kind edge group_claim_kind: %s", detail)
	}
}

// TestCrossplaneSatisfiedByGuardRejectsOduWithoutTheCompositeResource proves
// the guard fails closed when the direct Composite Resource candidate is
// missing: the extractor then yields two edges against the three-edge
// fixture.
func TestCrossplaneSatisfiedByGuardRejectsOduWithoutTheCompositeResource(t *testing.T) {
	t.Parallel()

	base := crossplaneSatisfiedByOduForTest(t)
	stripped := ifa.Odu{Name: base.Name, Facts: make([]facts.Envelope, 0, len(base.Facts))}
	dropped := false
	for _, fact := range base.Facts {
		if id, _ := fact.Payload["entity_id"].(string); id == crossplaneCompositeEdgeSource {
			dropped = true
			continue
		}
		stripped.Facts = append(stripped.Facts, fact)
	}
	if !dropped {
		t.Fatalf("Odù %q carries no %q fact; the composite-kind case is gone", base.Name, crossplaneCompositeEdgeSource)
	}

	ok, detail := resolveCrossplaneSatisfiedByMaterializedEdges(stripped, crossplaneSatisfiedByExpectedEdgesPath(repoRootDir(t)))
	if ok {
		t.Fatalf("guard accepted an Odù with no composite resource: %s", detail)
	}
}
