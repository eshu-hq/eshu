// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"strings"
	"testing"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// statementsFor returns the statements whose summary ends with step.
func statementsFor(stmts []sourcecypher.Statement, step string) []sourcecypher.Statement {
	var out []sourcecypher.Statement
	for _, s := range stmts {
		if strings.HasSuffix(s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string), " "+step) {
			out = append(out, s)
		}
	}
	return out
}

// TestWriterImageEdgesSeekBothImageLabels proves every image-anchored edge
// (HAS_SBOM, HAS_ATTESTATION, PRODUCES_IMAGE, CONTAINS_COMPONENT) is written
// by one explicit statement per image label: a single-platform manifest
// (:ContainerImage) and a multi-arch index (:ContainerImageIndex), each
// seeked by its digest index, so a multi-arch digest is not silently
// unanchored.
func TestWriterImageEdgesSeekBothImageLabels(t *testing.T) {
	exec := &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite()); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{
		"edge_merge HAS_SBOM ContainerImage", "edge_merge HAS_SBOM ContainerImageIndex",
		"component_merge Package ContainerImage", "component_merge Package ContainerImageIndex",
		"component_merge PackageVersion ContainerImage", "component_merge PackageVersion ContainerImageIndex",
		"component_retract ContainerImage", "component_retract ContainerImageIndex",
		"component_delete ContainerImage", "component_delete ContainerImageIndex",
	} {
		if got := statementsFor(exec.stmts, step); len(got) != 1 {
			t.Fatalf("step %q statements = %d, want 1; all:\n%s", step, len(got), strings.Join(summaries(exec.stmts), "\n"))
		}
	}
	want := map[string]string{
		"edge_merge HAS_SBOM ContainerImage":                 "MATCH (t:ContainerImage {digest: row.target_key})",
		"edge_merge HAS_SBOM ContainerImageIndex":            "MATCH (t:ContainerImageIndex {digest: row.target_key})",
		"component_merge Package ContainerImageIndex":        "MATCH (img:ContainerImageIndex {digest: row.via_digest})",
		"component_merge PackageVersion ContainerImageIndex": "MATCH (img:ContainerImageIndex {digest: row.via_digest})",
		"component_retract ContainerImageIndex":              "MATCH (img:ContainerImageIndex {digest: digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)",
		"component_delete ContainerImageIndex":               "MATCH (img:ContainerImageIndex {digest: n.subject_digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->()",
	}
	for step, fragment := range want {
		if cypher := statementsFor(exec.stmts, step)[0].Cypher; !strings.Contains(cypher, fragment) {
			t.Fatalf("%s missing %q:\n%s", step, fragment, cypher)
		}
	}
	// Both component retracts run before the node update, so they still read
	// the stored subject digest.
	order := strings.Join(summaries(exec.stmts), "\n")
	if strings.Index(order, "component_retract ContainerImageIndex") > strings.Index(order, "node_update") {
		t.Fatalf("index component retract must precede node_update:\n%s", order)
	}

	spec, _ := specFor(graphmodel.LabelCIRun)
	if out := renderEdgeMerge(spec.label, spec.edges[1], labelContainerImageIndex); !strings.Contains(out, "MATCH (t:ContainerImageIndex {digest: row.target_key})") ||
		!strings.Contains(out, "MERGE (n)-[e:PRODUCES_IMAGE]->(t)") {
		t.Fatalf("index PRODUCES_IMAGE merge:\n%s", out)
	}
	if got := imageTargets(graphmodel.AnchorRepository); len(got) != 1 || got[0] != graphmodel.AnchorRepository {
		t.Fatalf("a non-image anchor must keep one label, got %v", got)
	}
}

// TestEdgeRetractKeysIndexImagesByDigest proves the owned-edge retract keys
// a :ContainerImageIndex endpoint by digest, the same key the keep list
// carries, so a replay retracts nothing and a stale digest is retracted.
func TestEdgeRetractKeysIndexImagesByDigest(t *testing.T) {
	spec, _ := specFor(graphmodel.LabelSBOMDocument)
	if out := renderEdgeRetract(spec); !strings.Contains(out, "CASE WHEN t:ContainerImage OR t:ContainerImageIndex THEN t.digest") {
		t.Fatalf("retract does not key index images by digest:\n%s", out)
	}
	for _, s := range []string{
		ComponentIndexPackageMergeCypher, ComponentIndexVersionMergeCypher, ImpactImageIndexMergeCypher,
		renderEdgeMerge(spec.label, spec.edges[0], labelContainerImageIndex),
	} {
		if strings.Contains(s, "MERGE (t:") || strings.Contains(s, "MERGE (img:") || strings.Contains(s, "{{") {
			t.Fatalf("anchors must be MATCHed and fully rendered:\n%s", s)
		}
	}
}

// TestImpactWriterSeeksBothImageLabels proves AFFECTED_BY_IMAGE merges seek
// both image labels by digest and one group-anchored retract per label
// covers edges from either label.
func TestImpactWriterSeeksBothImageLabels(t *testing.T) {
	exec := &recordingExecutor{}
	group := advisorygroup.Group{ID: "CVE-2026-0002", ImageDigests: []string{digestA}}
	if _, err := NewEvidenceGraphWriter(exec, 0).ReconcileAdvisoryGroupImpactEdges(context.Background(), group); err != nil {
		t.Fatal(err)
	}
	var cyphers []string
	for _, s := range exec.stmts {
		cyphers = append(cyphers, s.Cypher)
	}
	joined := strings.Join(cyphers, "\n---\n")
	for _, want := range []string{
		"MATCH (img:ContainerImage {digest: row.key})",
		"MATCH (img:ContainerImageIndex {digest: row.key})",
		"MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_IMAGE]-(img:ContainerImage)\nWHERE NOT img.digest IN $keep",
		"MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_IMAGE]-(img:ContainerImageIndex)\nWHERE NOT img.digest IN $keep",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("impact statements missing %q:\n%s", want, joined)
		}
	}
}

// TestImpactWriterMatchesRepoScopedWorkloadKeys proves a supply-chain
// winner's repository-scoped workload key (workload:<repository id>, the
// shape supply_chain_impact_canonical_winners.workload_ids stores) reaches
// the repository's workloads through the indexed
// (:Repository {id})-[:DEFINES]->(:Workload) seek, while an exact workload id
// still matches (:Workload {id}). The retract keeps both, keyed the same way
// the merges match.
func TestImpactWriterMatchesRepoScopedWorkloadKeys(t *testing.T) {
	exec := &recordingExecutor{}
	const repoID = "repository:r_abcd1234"
	group := advisorygroup.Group{ID: "CVE-2026-0003", WorkloadIDs: []string{
		"workload:" + repoID + ":api", "workload:" + repoID, "workload:" + repoID, " ", "workload:legacy",
	}}
	if _, err := NewEvidenceGraphWriter(exec, 0).ReconcileAdvisoryGroupImpactEdges(context.Background(), group); err != nil {
		t.Fatal(err)
	}
	byCypher := map[string]sourcecypher.Statement{}
	for _, s := range exec.stmts {
		byCypher[s.Cypher] = s
	}
	exact, ok := byCypher[ImpactWorkloadMergeCypher]
	if !ok {
		t.Fatalf("no exact workload merge; statements:\n%s", strings.Join(summaries(exec.stmts), "\n"))
	}
	var exactKeys []string
	for _, row := range exact.Parameters["rows"].([]map[string]any) {
		exactKeys = append(exactKeys, row["key"].(string))
	}
	if strings.Join(exactKeys, ",") != "workload:legacy,workload:"+repoID+":api" {
		t.Fatalf("exact workload keys = %v", exactKeys)
	}
	repo, ok := byCypher[ImpactWorkloadRepoMergeCypher]
	if !ok || !strings.Contains(ImpactWorkloadRepoMergeCypher, "MATCH (r:Repository {id: row.repo_id})-[:DEFINES]->(w:Workload)") {
		t.Fatalf("repo-scoped workload merge missing or unanchored:\n%s", ImpactWorkloadRepoMergeCypher)
	}
	repoRows := repo.Parameters["rows"].([]map[string]any)
	if len(repoRows) != 1 || repoRows[0]["repo_id"] != repoID {
		t.Fatalf("repo-scoped rows = %v, want one row for %s", repoRows, repoID)
	}
	retract, ok := byCypher[ImpactWorkloadRetractCypher]
	if !ok {
		t.Fatal("no workload retract")
	}
	if keep := retract.Parameters["keep"].([]string); strings.Join(keep, ",") != "workload:legacy,workload:"+repoID+":api" {
		t.Fatalf("retract keep = %v", keep)
	}
	if keep := retract.Parameters["keep_repo_ids"].([]string); len(keep) != 1 || keep[0] != repoID {
		t.Fatalf("retract keep_repo_ids = %v", keep)
	}
	if !strings.Contains(ImpactWorkloadRetractCypher, "(r:Repository)-[:DEFINES]->(w) WHERE r.id IN $keep_repo_ids") {
		t.Fatalf("retract must keep repo-scoped workloads by the merge's DEFINES rule:\n%s", ImpactWorkloadRetractCypher)
	}
}

// TestRepoScopedWorkloadKey pins which workload keys are repository-scoped:
// only workload:repository:<id> with no name segment.
func TestRepoScopedWorkloadKey(t *testing.T) {
	for key, want := range map[string]string{
		"workload:repository:r_abcd1234":     "repository:r_abcd1234",
		"workload:repository:r_abcd1234:api": "",
		"workload:repository:":               "",
		"workload:legacy":                    "",
		"repository:r_abcd1234":              "",
	} {
		if got := repoScopedWorkloadRepoID(key); got != want {
			t.Errorf("repoScopedWorkloadRepoID(%q) = %q, want %q", key, got, want)
		}
	}
}
