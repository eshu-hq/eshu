// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/tools/internal/replay/schema"
)

// starterCassette and starterSpec are the committed starter artifacts a
// contributor regenerates and runs the suite against.
const (
	starterCassette = "testdata/starter-cassette.json"
	starterSpec     = "testdata/starter-spec.yaml"
)

// TestConformance is the headline check a contributor runs from their own clone:
//
//	go test ./internal/conformance -count=1
//
// It replays the starter cassette offline (zero provider credentials, zero
// Docker), derives the projected node/edge/correlation observation in memory,
// and asserts it against the starter spec using the SAME goldengate.Evaluate*
// logic the in-repo B-7 gate uses. A green run is the credential-free
// deterministic proof that the collector extraction is correct.
func TestConformance(t *testing.T) {
	report, err := Run(starterCassette, starterSpec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(report.Findings) == 0 {
		t.Fatal("conformance produced no findings: an empty report proves nothing")
	}
	if report.Failed() {
		var buf bytes.Buffer
		report.Write(&buf)
		t.Fatalf("conformance failed:\n%s", buf.String())
	}
}

// TestObserveDerivesStarterCounts locks the offline observation: the starter
// tape must project exactly one repository, two directories, three files, one
// package, five CONTAINS edges, one DEPENDS_ON edge, one repository->directory
// top-level correlation, two language-carrying files, and a DEPENDS_ON edge
// carrying its evidence kind and source_tool.
func TestObserveDerivesStarterCounts(t *testing.T) {
	envs := replayStarterFacts(t)
	obs, err := Observe(envs)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	wantNodes := map[string]int64{"Repository": 1, "Directory": 2, "File": 3, "Package": 1}
	for label, want := range wantNodes {
		if got := obs.NodeCounts[label]; got != want {
			t.Errorf("node %s = %d, want %d", label, got, want)
		}
	}
	wantEdges := map[string]int64{"CONTAINS": 5, "DEPENDS_ON": 1}
	for rel, want := range wantEdges {
		if got := obs.EdgeCounts[rel]; got != want {
			t.Errorf("%s edges = %d, want %d", rel, got, want)
		}
	}
	if got := obs.CorrelationCount("Repository", "CONTAINS", "Directory"); got != 1 {
		t.Errorf("Repository-CONTAINS-Directory (top level) = %d, want 1", got)
	}
	langs := obs.NodeProperty("File", "language")
	carriers := 0
	for _, v := range langs {
		if v != "" {
			carriers++
		}
	}
	if carriers != 2 {
		t.Errorf("language-carrying files = %d, want 2 (values %v)", carriers, langs)
	}

	// The DEPENDS_ON edge must carry the evidence kind and source_tool so the
	// evidence-narrowed correlation and edge-property assertions can run.
	depEdges := obs.CorrelationEdges[correlationKey("Repository", "DEPENDS_ON", "Package")]
	if len(depEdges) != 1 {
		t.Fatalf("Repository-DEPENDS_ON-Package edges = %d, want 1", len(depEdges))
	}
	if got := depEdges[0].Properties["source_tool"]; got != "starter" {
		t.Errorf("DEPENDS_ON source_tool = %q, want starter", got)
	}
	if !evidenceContainsAll(depEdges[0].EvidenceKinds, []string{"starter_manifest_reference"}) {
		t.Errorf("DEPENDS_ON evidence_kinds = %v, want to contain starter_manifest_reference", depEdges[0].EvidenceKinds)
	}
}

// healthyStarterObservation is the in-memory observation that exactly satisfies
// the committed starter spec. Tests mutate a copy to prove an assertion bites.
func healthyStarterObservation() Observation {
	return Observation{
		NodeCounts: map[string]int64{"Repository": 1, "Directory": 2, "File": 3, "Package": 1},
		EdgeCounts: map[string]int64{"CONTAINS": 5, "DEPENDS_ON": 1},
		CorrelationEdges: map[string][]EdgeObservation{
			correlationKey("Repository", "CONTAINS", "Directory"): {{}},
			correlationKey("Repository", "DEPENDS_ON", "Package"): {{
				EvidenceKinds: []string{"starter_manifest_reference"},
				Properties:    map[string]string{"source_tool": "starter"},
			}},
		},
		NodeProps: map[string]map[string][]string{
			"File": {"language": {"", "go", "go"}},
		},
	}
}

// TestEvaluateFailsWhenADirectoryIsDropped proves the shared assertions actually
// bite: an observation that lost a nested directory (the #4019 class of
// projection drop) must fail the required Directory count floor. A conformance
// suite whose assertions cannot fail would be false-green.
func TestEvaluateFailsWhenADirectoryIsDropped(t *testing.T) {
	snap, err := LoadSpec(starterSpec)
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}

	healthy := healthyStarterObservation()
	if r := Evaluate(healthy, snap); r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("healthy observation unexpectedly failed:\n%s", buf.String())
	}

	// Drop one directory (and its CONTAINS edge): the Directory floor [2,2] and
	// the CONTAINS floor [5,5] must now fail.
	dropped := healthy
	dropped.NodeCounts = map[string]int64{"Repository": 1, "Directory": 1, "File": 3, "Package": 1}
	dropped.EdgeCounts = map[string]int64{"CONTAINS": 4, "DEPENDS_ON": 1}
	r := Evaluate(dropped, snap)
	if !r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("dropped-directory observation should fail the gate but passed:\n%s", buf.String())
	}
}

// TestEvaluateHonorsEvidenceAndEdgeProperty is the regression guard for the
// false-green class codex flagged: the driver must apply a correlation's
// evidence_kinds narrowing and its required_edge_properties, not just count the
// bare triple. Both an unrelated-evidence edge and a wrong-source_tool edge must
// fail, exactly as the in-repo gate would reject them.
func TestEvaluateHonorsEvidenceAndEdgeProperty(t *testing.T) {
	snap, err := LoadSpec(starterSpec)
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}

	depKey := correlationKey("Repository", "DEPENDS_ON", "Package")

	// (a) A DEPENDS_ON edge that does NOT carry the required evidence kind must
	// not satisfy the evidence-narrowed correlation (count narrows to 0), even
	// though the bare triple exists and the edge counts/node counts are right.
	wrongEvidence := healthyStarterObservation()
	wrongEvidence.CorrelationEdges[depKey] = []EdgeObservation{{
		EvidenceKinds: []string{"some_other_tool_reference"},
		Properties:    map[string]string{"source_tool": "starter"},
	}}
	if r := Evaluate(wrongEvidence, snap); !r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("edge with unrelated evidence kind should fail the narrowed correlation but passed:\n%s", buf.String())
	}

	// (b) A DEPENDS_ON edge with the right evidence kind but a source_tool
	// outside the allowed set must fail the edge-property assertion.
	wrongTool := healthyStarterObservation()
	wrongTool.CorrelationEdges[depKey] = []EdgeObservation{{
		EvidenceKinds: []string{"starter_manifest_reference"},
		Properties:    map[string]string{"source_tool": "argocd"},
	}}
	if r := Evaluate(wrongTool, snap); !r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("edge stamped with a disallowed source_tool should fail the edge-property check but passed:\n%s", buf.String())
	}
}

// TestEvaluateEnforcesSelfLoopBound is the regression guard for the codex P2
// finding: the offline conformance driver must evaluate required_self_loops, not
// silently drop them the way it did before the wiring (only the live gate
// enforced the bound). The starter corpus projects zero self-loops, so the
// committed [0,0] bound holds for the healthy observation; a spurious
// (File {language=go})-[:CALLS]->(self) loop — the eshu-hq/eshu#5332
// declaration-vs-call-site class — must push the count past the max=0 ceiling
// and fail the gate offline, exactly as the live gate's checkRequiredSelfLoops
// would. Before the wiring this test fails at the second assertion: the
// self-loop assertion is never evaluated and the spurious loop passes unnoticed.
func TestEvaluateEnforcesSelfLoopBound(t *testing.T) {
	snap, err := LoadSpec(starterSpec)
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}

	// Healthy: the starter tape has no self-loops, so the [0,0] bound holds.
	healthy := healthyStarterObservation()
	if r := Evaluate(healthy, snap); r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("healthy observation unexpectedly failed the self-loop bound:\n%s", buf.String())
	}

	// A spurious self-loop on a go File must exceed the max=0 ceiling and fail.
	spurious := healthyStarterObservation()
	spurious.SelfLoops = []SelfLoopObservation{{
		Label:        "File",
		Relationship: "CALLS",
		Properties:   map[string]string{"language": "go"},
	}}
	if r := Evaluate(spurious, snap); !r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("spurious self-loop should exceed the max=0 bound and fail the gate but passed:\n%s", buf.String())
	}

	// A self-loop scoped to a different language must NOT satisfy the go-scoped
	// assertion (it is a different count), so the go bound still reads 0 and the
	// gate passes — the node-property narrowing is real, not ignored.
	otherLang := healthyStarterObservation()
	otherLang.SelfLoops = []SelfLoopObservation{{
		Label:        "File",
		Relationship: "CALLS",
		Properties:   map[string]string{"language": "rust"},
	}}
	if r := Evaluate(otherLang, snap); r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("a rust-scoped self-loop must not trip the go-scoped [0,0] bound but the gate failed:\n%s", buf.String())
	}
}

// TestObserveRejectsMalformedFact proves a cassette fact missing a required
// payload field fails loudly instead of projecting a silently-empty graph that
// would look green.
func TestObserveRejectsMalformedFact(t *testing.T) {
	envs := []facts.Envelope{
		{FactKind: factKindRepository, Payload: map[string]any{"repo_id": "x", "name": "x", "path": "/x"}},
		// directory missing parent_path
		{FactKind: factKindDirectory, Payload: map[string]any{"path": "/x/src", "name": "src", "repo_id": "x", "depth": 0}},
	}
	if _, err := Observe(envs); err == nil {
		t.Fatal("Observe accepted a directory fact with no parent_path")
	}
}

// TestStarterCassetteIsSchemaValid proves the committed starter tape validates
// against the R-3 cassette JSON Schema (the offline author-time validator), so
// the documented `validate` step in the README cannot silently rot.
func TestStarterCassetteIsSchemaValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Clean(starterCassette))
	if err != nil {
		t.Fatalf("read starter cassette: %v", err)
	}
	if err := schema.ValidateCassetteBytes(starterCassette, data); err != nil {
		t.Fatalf("starter cassette is not schema-valid: %v", err)
	}
}

// TestRunIsDeterministic proves two replays of the same tape produce the same
// pass/fail outcome and finding count — the determinism the framework promises.
func TestRunIsDeterministic(t *testing.T) {
	first, err := Run(starterCassette, starterSpec)
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	second, err := Run(starterCassette, starterSpec)
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if first.Failed() != second.Failed() || len(first.Findings) != len(second.Findings) {
		t.Fatalf("non-deterministic: run1 failed=%v findings=%d, run2 failed=%v findings=%d",
			first.Failed(), len(first.Findings), second.Failed(), len(second.Findings))
	}
}

// TestEvaluateUsesCorrelationCountWhenEvidenceKindsEmpty proves that
// Evaluate evaluates unfiltered required_correlations (no evidence_kinds) via
// Observation.CorrelationCount and fails when the correlation edge is missing.
func TestEvaluateUsesCorrelationCountWhenEvidenceKindsEmpty(t *testing.T) {
	snap, err := LoadSpec(starterSpec)
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	obs := healthyStarterObservation()
	if got := obs.CorrelationCount("Repository", "CONTAINS", "Directory"); got != 1 {
		t.Fatalf("CorrelationCount(Repository, CONTAINS, Directory) = %d, want 1", got)
	}
	delete(obs.CorrelationEdges, correlationKey("Repository", "CONTAINS", "Directory"))
	if r := Evaluate(obs, snap); !r.Failed() {
		var buf bytes.Buffer
		r.Write(&buf)
		t.Fatalf("missing unfiltered correlation should fail Evaluate but passed:\n%s", buf.String())
	}
}

// replayStarterFacts drains the starter cassette into the flat envelope slice the
// observation consumes, using the shared cassette replay Source.
func replayStarterFacts(t *testing.T) []facts.Envelope {
	t.Helper()
	envs, err := replayFacts(starterCassette)
	if err != nil {
		t.Fatalf("replayFacts: %v", err)
	}
	return envs
}
