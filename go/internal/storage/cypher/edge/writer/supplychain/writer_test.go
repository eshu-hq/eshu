// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

var (
	digestA = "sha256:" + strings.Repeat("a", 64)
	fence1  = graphmodel.Fence{Token: 1, ObservedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
)

type recordingExecutor struct {
	stmts []sourcecypher.Statement
	err   error
}

func (e *recordingExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.stmts = append(e.stmts, stmt)
	return e.err
}

func summaries(stmts []sourcecypher.Statement) []string {
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		out = append(out, s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string))
	}
	return out
}

func sbomWrite() graphmodel.Write {
	return graphmodel.Write{
		Family: graphmodel.FamilySBOMAttestation, ScopeID: "scope", GenerationID: "gen",
		Nodes: []graphmodel.Node{{
			Label: graphmodel.LabelSBOMDocument, ID: "doc-1", Fence: fence1, ComponentsComplete: true,
			Properties: map[string]any{"subject_digest": digestA, "format": "cyclonedx", "parse_status": nil},
			Edges: []graphmodel.Edge{
				{Type: graphmodel.RelHasSBOM, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: digestA},
				{Type: graphmodel.RelContainsComponent, TargetLabel: graphmodel.AnchorPackage, TargetKey: "pkg:npm/x", ViaDigest: digestA},
				{Type: graphmodel.RelContainsComponent, TargetLabel: graphmodel.AnchorPackageVersion, TargetKey: "pkg:npm/x", TargetVersion: "1.0.0", ViaDigest: digestA},
			},
		}},
		Deletions: []graphmodel.Deletion{{Label: graphmodel.LabelSBOMDocument, ID: "doc-0", Fence: fence1}},
	}
}

func TestWriterSBOMStatementOrder(t *testing.T) {
	exec := &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"label=SBOMDocument rows=1 component_retract ContainerImage",
		"label=SBOMDocument rows=1 component_retract ContainerImageIndex",
		"label=SBOMDocument rows=1 node_create",
		"label=SBOMDocument rows=1 node_update",
		"label=SBOMDocument rows=1 edge_merge HAS_SBOM ContainerImage",
		"label=SBOMDocument rows=1 edge_merge HAS_SBOM ContainerImageIndex",
		"label=SBOMDocument rows=1 component_merge Package ContainerImage",
		"label=SBOMDocument rows=1 component_merge Package ContainerImageIndex",
		"label=SBOMDocument rows=1 component_merge PackageVersion ContainerImage",
		"label=SBOMDocument rows=1 component_merge PackageVersion ContainerImageIndex",
		"label=SBOMDocument rows=1 edge_retract",
		"label=SBOMDocument rows=1 component_delete ContainerImage",
		"label=SBOMDocument rows=1 component_delete ContainerImageIndex",
		"label=SBOMDocument rows=1 node_delete",
	}
	got := summaries(exec.stmts)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("order =\n%s", strings.Join(got, "\n"))
	}
	for i, s := range exec.stmts {
		retract := strings.Contains(want[i], "retract") || strings.Contains(want[i], "delete")
		if retract != (s.Operation == sourcecypher.OperationCanonicalRetract) {
			t.Fatalf("%s operation = %v", want[i], s.Operation)
		}
	}
	keep := exec.stmts[0].Parameters["rows"].([]map[string]any)[0]["keep"].([]string)
	wantKeep := []string{digestA + "|PackageVersion|pkg:npm/x|1.0.0", digestA + "|Package|pkg:npm/x"}
	if strings.Join(keep, ",") != strings.Join(wantKeep, ",") {
		t.Fatalf("component keep = %v", keep)
	}
	if k := exec.stmts[10].Parameters["rows"].([]map[string]any)[0]["keep"].([]string); len(k) != 1 || k[0] != "HAS_SBOM|"+digestA {
		t.Fatalf("edge keep = %v", k)
	}
}

func TestRenderedCypherShapes(t *testing.T) {
	spec, _ := specFor(graphmodel.LabelCIRun)
	merge := renderEdgeMerge(spec.label, spec.edges[0], spec.edges[0].targetLabel)
	for _, want := range []string{
		"MATCH (n:CIRun {id: row.id})",
		"MATCH (t:Repository {id: row.target_key})",
		"MERGE (t)-[e:RUNS_PIPELINE]->(n)",
	} {
		if !strings.Contains(merge, want) {
			t.Fatalf("merge missing %q:\n%s", want, merge)
		}
	}
	if out := renderEdgeMerge(spec.label, spec.edges[1], spec.edges[1].targetLabel); !strings.Contains(out, "MATCH (t:ContainerImage {digest: row.target_key})") ||
		!strings.Contains(out, "MERGE (n)-[e:PRODUCES_IMAGE]->(t)") {
		t.Fatalf("outbound merge:\n%s", out)
	}
	if out := renderEdgeRetract(spec); !strings.Contains(out, "MATCH (n)-[e:RUNS_PIPELINE|PRODUCES_IMAGE]-(t)") {
		t.Fatalf("retract:\n%s", out)
	}
	for _, s := range []string{renderEdgeMerge(spec.label, spec.edges[0], spec.edges[0].targetLabel), render(NodeUpdateCypherTemplate, "CIRun"), renderEdgeRetract(spec)} {
		if strings.Contains(s, "{{") || strings.Contains(s, "}}") {
			t.Fatalf("unrendered placeholder:\n%s", s)
		}
	}
	for _, s := range []string{ComponentPackageMergeCypher, ComponentVersionMergeCypher, renderEdgeMerge(spec.label, spec.edges[0], spec.edges[0].targetLabel)} {
		if strings.Contains(s, "MERGE (t:") || strings.Contains(s, "MERGE (img:") {
			t.Fatalf("anchors must be MATCHed, never MERGEd:\n%s", s)
		}
	}
}

func TestWriterRejectsUndeclaredPropertyBeforeAnyStatement(t *testing.T) {
	exec := &recordingExecutor{}
	write := graphmodel.Write{Family: graphmodel.FamilySecurityAlert, Nodes: []graphmodel.Node{{
		Label: graphmodel.LabelSecurityAlert, ID: "a", Fence: fence1,
		Properties: map[string]any{"secret_type": "token", "secret": "raw"},
	}}}
	_, err := NewEvidenceGraphWriter(exec, 0).WriteSecurityAlertGraph(context.Background(), write)
	if err == nil || len(exec.stmts) != 0 {
		t.Fatalf("err = %v, statements = %d", err, len(exec.stmts))
	}
}

func TestWriterRejectsForeignLabelsEdgesAndFamilies(t *testing.T) {
	cases := map[string]graphmodel.Write{
		"label in wrong family": {Family: graphmodel.FamilyCICD, Nodes: []graphmodel.Node{{Label: graphmodel.LabelSecurityAlert, ID: "a"}}},
		"unowned edge": {Family: graphmodel.FamilyCICD, Nodes: []graphmodel.Node{{
			Label: graphmodel.LabelCIRun, ID: "r",
			Edges: []graphmodel.Edge{{Type: graphmodel.RelFlagsRepository, TargetLabel: graphmodel.AnchorRepository, TargetKey: "x"}},
		}}},
		"blank id":         {Family: graphmodel.FamilyCICD, Nodes: []graphmodel.Node{{Label: graphmodel.LabelCIRun}}},
		"foreign deletion": {Family: graphmodel.FamilyCICD, Deletions: []graphmodel.Deletion{{Label: graphmodel.LabelSBOMDocument, ID: "d"}}},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			exec := &recordingExecutor{}
			if _, err := NewEvidenceGraphWriter(exec, 0).WriteCICDGraph(context.Background(), write); err == nil || len(exec.stmts) != 0 {
				t.Fatalf("err = %v statements = %d", err, len(exec.stmts))
			}
		})
	}
	exec := &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(exec, 0).WriteCICDGraph(context.Background(), graphmodel.Write{Family: graphmodel.FamilySecurityAlert}); err == nil {
		t.Fatal("a write sent to the wrong port must fail")
	}
}

func TestWriterContentHashIsStableAndFenceSensitive(t *testing.T) {
	hashOf := func(write graphmodel.Write) string {
		exec := &recordingExecutor{}
		if _, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), write); err != nil {
			t.Fatal(err)
		}
		return exec.stmts[2].Parameters["rows"].([]map[string]any)[0]["content_hash"].(string)
	}
	first, replay := hashOf(sbomWrite()), hashOf(sbomWrite())
	if first == "" || first != replay {
		t.Fatalf("replay hash %q != %q", replay, first)
	}
	newer := sbomWrite()
	newer.Nodes[0].Fence.Token = 2
	changed := sbomWrite()
	changed.Nodes[0].Properties["format"] = "spdx"
	if hashOf(newer) == first || hashOf(changed) == first {
		t.Fatal("hash must change with the fence and the properties")
	}
}

func TestWriterWrapsExecutorErrors(t *testing.T) {
	sentinel := errors.New("bolt down")
	exec := &recordingExecutor{err: sentinel}
	_, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite())
	if !errors.Is(err, sentinel) || len(exec.stmts) != 1 {
		t.Fatalf("err = %v statements = %d", err, len(exec.stmts))
	}
}

func TestImpactWriterFiltersAndRetracts(t *testing.T) {
	exec := &recordingExecutor{}
	group := advisorygroup.Group{ID: "CVE-2026-0001", ImageDigests: []string{digestA, "sha256:short", digestA}, WorkloadIDs: []string{" ", "workload:b", "workload:a"}}
	if _, err := NewEvidenceGraphWriter(exec, 0).ReconcileAdvisoryGroupImpactEdges(context.Background(), group); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 6 {
		t.Fatalf("statements = %v", summaries(exec.stmts))
	}
	if keep := exec.stmts[2].Parameters["keep"].([]string); len(keep) != 1 || keep[0] != digestA {
		t.Fatalf("image keep = %v", keep)
	}
	if exec.stmts[1].Cypher != ImpactImageIndexMergeCypher {
		t.Fatalf("index image merge = %#v", exec.stmts[1])
	}
	if keep := exec.stmts[3].Parameters["keep"].([]string); len(keep) != 1 || keep[0] != digestA || exec.stmts[3].Cypher != ImpactImageIndexRetractCypher {
		t.Fatalf("index image retract = %#v", exec.stmts[3])
	}
	if keep := exec.stmts[5].Parameters["keep"].([]string); strings.Join(keep, ",") != "workload:a,workload:b" {
		t.Fatalf("workload keep = %v", keep)
	}
	if exec.stmts[0].Parameters["id"] != group.ID || exec.stmts[0].Cypher != ImpactImageMergeCypher {
		t.Fatalf("image merge = %#v", exec.stmts[0])
	}

	// No members: no merge, but the retracts still clear stale edges.
	exec = &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(exec, 0).ReconcileAdvisoryGroupImpactEdges(context.Background(), advisorygroup.Group{ID: "CVE-1"}); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 3 || exec.stmts[0].Cypher != ImpactImageRetractCypher || exec.stmts[1].Cypher != ImpactImageIndexRetractCypher || exec.stmts[2].Cypher != ImpactWorkloadRetractCypher {
		t.Fatalf("statements = %v", summaries(exec.stmts))
	}
}
