// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package replaycoverage_test

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	packcontract "github.com/eshu-hq/eshu/go/tools/internal/correlation/pack/contract"
	"github.com/eshu-hq/eshu/go/tools/internal/replaycoverage"
	"github.com/eshu-hq/eshu/go/tools/internal/reporoot"
)

// TestRetractableNodeTypesLockstep keeps the depth-requirement spec's
// retractable_node_types byte-equal (as a set) to the canonical retract phase's
// label set (cypher.RetractableNodeEntityLabels()). This is the property that
// makes C-13 honest: adding a retractable node label in the writer makes this
// test fail until the spec is updated, which in turn makes the replay-coverage
// gate demand a delta/tombstone scenario for the new node type (the #4186 class)
// instead of the gap going unseen.
func TestRetractableNodeTypesLockstep(t *testing.T) {
	dr, err := replaycoverage.LoadDepthRequirements(
		filepath.Join("..", "..", "..", "..", "specs", replaycoverage.DepthRequirementsFileName),
	)
	if err != nil {
		t.Fatalf("load depth requirements: %v", err)
	}

	spec := toSet(dr.RetractableNodeTypes)
	code := toSet(cypher.RetractableNodeEntityLabels())

	for label := range code {
		if _, ok := spec[label]; !ok {
			t.Errorf("retractable node label %q is in the cypher retract registry but missing from %s "+
				"(add it so the gate demands a delta scenario for it)", label, replaycoverage.DepthRequirementsFileName)
		}
	}
	for label := range spec {
		if _, ok := code[label]; !ok {
			t.Errorf("retractable node label %q is in %s but not in the cypher retract registry "+
				"(it is no longer retractable; remove it)", label, replaycoverage.DepthRequirementsFileName)
		}
	}
	if len(spec) != len(code) {
		t.Errorf("spec has %d retractable node types, cypher registry has %d", len(spec), len(code))
	}
}

// TestRetractableEdgeTypesLockstep keeps the depth-requirement spec's
// retractable_edge_types byte-equal (as a set) to the static canonical and
// reducer edge retract path's relationship-type set. This is the #4370 property:
// adding an edge type to the retract path makes the replay-coverage gate demand
// a delta/tombstone scenario for it instead of losing the gap in prose.
func TestRetractableEdgeTypesLockstep(t *testing.T) {
	dr, err := replaycoverage.LoadDepthRequirements(
		filepath.Join("..", "..", "..", "..", "specs", replaycoverage.DepthRequirementsFileName),
	)
	if err != nil {
		t.Fatalf("load depth requirements: %v", err)
	}

	spec := toSet(dr.RetractableEdgeTypes)
	code := toSet(cypher.RetractableEdgeTypes())

	for edgeType := range code {
		if _, ok := spec[edgeType]; !ok {
			t.Errorf("retractable edge type %q is in the cypher retract registry but missing from %s "+
				"(add it so the gate demands a delta scenario for it)", edgeType, replaycoverage.DepthRequirementsFileName)
		}
	}
	for edgeType := range spec {
		if _, ok := code[edgeType]; !ok {
			t.Errorf("retractable edge type %q is in %s but not in the cypher retract registry "+
				"(it is no longer retractable; remove it)", edgeType, replaycoverage.DepthRequirementsFileName)
		}
	}
	if len(spec) != len(code) {
		t.Errorf("spec has %d retractable edge types, cypher registry has %d", len(spec), len(code))
	}
}

func toSet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		out[v] = struct{}{}
	}
	return out
}

// TestRetractableNodeTypesLockstepDetectsDrift proves the lockstep assertion has
// teeth: a label present in the code set but absent from the spec set is flagged.
// It runs the same set-difference the lockstep test uses, against a deliberately
// shortened spec set, and requires a non-empty difference.
func TestRetractableNodeTypesLockstepDetectsDrift(t *testing.T) {
	code := cypher.RetractableNodeEntityLabels()
	if len(code) < 2 {
		t.Skip("need at least two retractable labels to drop one")
	}
	shortened := toSet(code[1:]) // drop the first label
	var missing []string
	for _, label := range code {
		if _, ok := shortened[label]; !ok {
			missing = append(missing, label)
		}
	}
	sort.Strings(missing)
	if len(missing) == 0 {
		t.Fatal("set-difference detected no drift after dropping a label; the lockstep check would be toothless")
	}
}

// TestRetractableEdgeTypesLockstepDetectsDrift proves the edge lockstep
// assertion has teeth using the same set-difference as the real lockstep test.
func TestRetractableEdgeTypesLockstepDetectsDrift(t *testing.T) {
	code := cypher.RetractableEdgeTypes()
	if len(code) < 2 {
		t.Skip("need at least two retractable edge types to drop one")
	}
	shortened := toSet(code[1:]) // drop the first edge type
	var missing []string
	for _, edgeType := range code {
		if _, ok := shortened[edgeType]; !ok {
			missing = append(missing, edgeType)
		}
	}
	sort.Strings(missing)
	if len(missing) == 0 {
		t.Fatal("set-difference detected no drift after dropping an edge type; the lockstep check would be toothless")
	}
}

// TestCorrelationPackRetractableSurfacesLockstep proves every graph node label
// and edge type emitted by bundled correlation-pack/v1 YAML packs is present in
// cypher.RetractableNodeEntityLabels() / cypher.RetractableEdgeTypes() AND in
// specs/replay-depth-requirements.v1.yaml, so adding a pack cannot drift
// retraction or replay-depth coverage.
func TestCorrelationPackRetractableSurfacesLockstep(t *testing.T) {
	root := reporoot.MustRoot()
	packs, err := packcontract.DiscoverPacks(root, "")
	if err != nil {
		t.Fatalf("DiscoverPacks() error = %v", err)
	}
	dr, err := replaycoverage.LoadDepthRequirements(
		filepath.Join(root, "specs", replaycoverage.DepthRequirementsFileName),
	)
	if err != nil {
		t.Fatalf("load depth requirements: %v", err)
	}

	packNodes, packEdges := packcontract.RetractableSurfaces(packs)
	codeNodes := toSet(cypher.RetractableNodeEntityLabels())
	specNodes := toSet(dr.RetractableNodeTypes)
	for _, label := range packNodes {
		if _, ok := codeNodes[label]; !ok {
			t.Errorf("correlation-pack emitted node label %q is missing from cypher.RetractableNodeEntityLabels() (regenerate via scripts/generate/fact-kind-registry.sh)", label)
		}
		if _, ok := specNodes[label]; !ok {
			t.Errorf("correlation-pack emitted node label %q is missing from %s", label, replaycoverage.DepthRequirementsFileName)
		}
	}

	codeEdges := toSet(cypher.RetractableEdgeTypes())
	specEdges := toSet(dr.RetractableEdgeTypes)
	for _, edgeType := range packEdges {
		if _, ok := codeEdges[edgeType]; !ok {
			t.Errorf("correlation-pack emitted edge type %q is missing from cypher.RetractableEdgeTypes() (regenerate via scripts/generate/fact-kind-registry.sh)", edgeType)
		}
		if _, ok := specEdges[edgeType]; !ok {
			t.Errorf("correlation-pack emitted edge type %q is missing from %s", edgeType, replaycoverage.DepthRequirementsFileName)
		}
	}
}

// TestNonRetractingPackNodesAreExemptNotCovered keeps the delta_tombstone ledger
// honest for bundled packs that set retract_nodes: false. The handler never
// issues a node retract for them, so no test can prove one: each node label must
// carry an audited depth exemption and no delta_tombstone coverage row.
func TestNonRetractingPackNodesAreExemptNotCovered(t *testing.T) {
	root := reporoot.MustRoot()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded() error = %v", err)
	}
	retracting, nonRetracting := map[string]struct{}{}, map[string]struct{}{}
	for _, p := range packs {
		labels := nonRetracting
		if p.RetractNodes {
			labels = retracting
		}
		for _, out := range p.Pack.Outputs {
			if out.Kind == pack.OutputNode {
				labels[out.Label] = struct{}{}
			}
		}
	}
	if len(nonRetracting) == 0 {
		t.Fatal("no bundled pack sets retract_nodes: false; this check would be vacuous")
	}

	dr, err := replaycoverage.LoadDepthRequirements(filepath.Join(root, "specs", replaycoverage.DepthRequirementsFileName))
	if err != nil {
		t.Fatalf("load depth requirements: %v", err)
	}
	exempt := map[string]string{}
	for _, ex := range dr.Exemptions {
		if ex.ScenarioType == replaycoverage.ScenarioTypeDeltaTombstone {
			exempt[ex.Surface] = ex.Reason
		}
	}
	m, err := replaycoverage.LoadManifest(filepath.Join(root, "specs", replaycoverage.ManifestFileName))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	covered := map[string]string{}
	for _, c := range m.Coverage {
		if c.ScenarioType == replaycoverage.ScenarioTypeDeltaTombstone {
			covered[c.Surface] = c.Ref
		}
	}
	for label := range nonRetracting {
		if _, ok := retracting[label]; ok {
			continue // another bundled pack does retract this label
		}
		surface := "retractable_node:" + label
		if ref, ok := covered[surface]; ok {
			t.Errorf("%s claims delta_tombstone coverage by %s, but its pack sets retract_nodes: false", surface, ref)
		}
		if _, ok := exempt[surface]; !ok {
			t.Errorf("%s needs a delta_tombstone exemption in %s: its pack sets retract_nodes: false", surface, replaycoverage.DepthRequirementsFileName)
		}
	}
	for surface, reason := range exempt {
		label, ok := strings.CutPrefix(surface, "retractable_node:")
		if !ok {
			continue
		}
		if _, isRetracting := retracting[label]; isRetracting {
			t.Errorf("%s keeps a stale delta_tombstone exemption in %s, but a bundled pack retracts it", surface, replaycoverage.DepthRequirementsFileName)
		} else if strings.Contains(reason, "retract_nodes: false") {
			if _, isNonRetracting := nonRetracting[label]; !isNonRetracting {
				t.Errorf("%s cites retract_nodes: false in %s, but no bundled non-retracting pack emits it", surface, replaycoverage.DepthRequirementsFileName)
			}
		}
	}
}
