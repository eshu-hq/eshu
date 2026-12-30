// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package supplychain

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	cypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"
)

// The anchor proofs run with the writer_live_test.go command and fixture.
// They seed the anchors the real writers produce: a multi-arch
// :ContainerImageIndex (oci_registry_canonical_writer.go), a
// (:Repository)-[:DEFINES]->(:Workload) pair (canonical.go), and a canonical
// repository:r_<hex> Repository.

// TestLiveSupplyChainImageIndexAnchors proves HAS_SBOM, HAS_ATTESTATION,
// CONTAINS_COMPONENT, PRODUCES_IMAGE, and AFFECTED_BY_IMAGE attach to a
// :ContainerImageIndex digest exactly once, a replay writes nothing, and a
// digest move retracts every edge the index held.
func TestLiveSupplyChainImageIndexAnchors(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	index := "sha256:" + strings.Repeat("c", 48) + f.suffix[len(f.suffix)-16:]
	f.exec.exec(t, `MERGE (i:ContainerImageIndex:OciImageIndex {uid: $uid}) SET i.digest = $digest, i.id = $uid`,
		map[string]any{"uid": "oci-index-" + f.suffix, "digest": index})
	params := map[string]any{"s": f.suffix, "idx": index}
	countOnIndex := func(rel string) int64 {
		t.Helper()
		rows := f.exec.read(t, `MATCH (i:ContainerImageIndex {digest: $idx})-[e:`+rel+`]-() RETURN count(e) AS c`, params)
		return rows[0]["c"].(int64)
	}

	sbom := f.sbom(1, index, true,
		f.component(graphmodel.AnchorPackage, f.pkg, "", index),
		f.component(graphmodel.AnchorPackageVersion, f.pkg, "1", index),
	)
	sbom.Nodes = append(sbom.Nodes, graphmodel.Node{
		Label: graphmodel.LabelAttestation, ID: "att-" + f.suffix, Fence: graphmodel.Fence{Token: 1, ObservedAt: time.Unix(100, 0)},
		Properties: map[string]any{"subject_digest": index},
		Edges:      []graphmodel.Edge{{Type: graphmodel.RelHasAttestation, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: index}},
	})
	got, err := f.writer.WriteSBOMAttestationGraph(ctx, sbom)
	if err != nil || got.EdgesCreated != 4 {
		t.Fatalf("sbom on index = %#v, %v; want HAS_SBOM, HAS_ATTESTATION, and two CONTAINS_COMPONENT", got, err)
	}
	cicd := graphmodel.Write{Family: graphmodel.FamilyCICD, ScopeID: "scope-" + f.suffix, GenerationID: "gen", Nodes: []graphmodel.Node{{
		Label: graphmodel.LabelCIRun, ID: "run-idx-" + f.suffix, Fence: graphmodel.Fence{Token: 1, ObservedAt: time.Unix(100, 0)},
		Properties: map[string]any{"provider": "github_actions"},
		Edges:      []graphmodel.Edge{{Type: graphmodel.RelProducesImage, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: index}},
	}}}
	if got, err := f.writer.WriteCICDGraph(ctx, cicd); err != nil || got.EdgesCreated != 1 {
		t.Fatalf("PRODUCES_IMAGE on index = %#v, %v", got, err)
	}
	group := advisorygroup.Group{ID: f.group, ImageDigests: []string{index}}
	if got, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || got.EdgesCreated != 1 {
		t.Fatalf("AFFECTED_BY_IMAGE on index = %#v, %v", got, err)
	}
	for rel, want := range map[string]int64{"HAS_SBOM": 1, "HAS_ATTESTATION": 1, "CONTAINS_COMPONENT": 2, "PRODUCES_IMAGE": 1, "AFFECTED_BY_IMAGE": 1} {
		if c := countOnIndex(rel); c != want {
			t.Fatalf("%s on the index = %d, want %d", rel, c, want)
		}
	}

	// Replays change nothing and duplicate nothing.
	if replay, err := f.writer.WriteSBOMAttestationGraph(ctx, sbom); err != nil || replay != (graphmodel.WriteStats{}) {
		t.Fatalf("sbom replay = %#v, %v", replay, err)
	}
	if replay, err := f.writer.WriteCICDGraph(ctx, cicd); err != nil || replay != (graphmodel.WriteStats{}) {
		t.Fatalf("cicd replay = %#v, %v", replay, err)
	}
	if replay, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || replay != (advisorygroup.WriteStats{}) {
		t.Fatalf("impact replay = %#v, %v", replay, err)
	}

	// The subject moves to single-arch digest A: every index edge retracts.
	moved := f.sbom(2, f.digestA, true, f.component(graphmodel.AnchorPackage, f.pkg, "", f.digestA))
	moved.Nodes = append(moved.Nodes, graphmodel.Node{
		Label: graphmodel.LabelAttestation, ID: "att-" + f.suffix, Fence: graphmodel.Fence{Token: 2, ObservedAt: time.Unix(100, 0)},
		Properties: map[string]any{"subject_digest": f.digestA},
		Edges:      []graphmodel.Edge{{Type: graphmodel.RelHasAttestation, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: f.digestA}},
	})
	if _, err := f.writer.WriteSBOMAttestationGraph(ctx, moved); err != nil {
		t.Fatal(err)
	}
	cicd.Nodes[0].Edges = nil
	if _, err := f.writer.WriteCICDGraph(ctx, cicd); err != nil {
		t.Fatal(err)
	}
	group.ImageDigests = []string{f.digestA}
	if _, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"HAS_SBOM", "HAS_ATTESTATION", "CONTAINS_COMPONENT", "PRODUCES_IMAGE", "AFFECTED_BY_IMAGE"} {
		if c := countOnIndex(rel); c != 0 {
			t.Fatalf("%s left on the stale index digest = %d", rel, c)
		}
	}
	if c := f.count(t, `MATCH (img:ContainerImage {digest: $a})-[e:HAS_SBOM|HAS_ATTESTATION|CONTAINS_COMPONENT|AFFECTED_BY_IMAGE]-() RETURN count(e) AS c`); c != 4 {
		t.Fatalf("edges on the new single-arch digest = %d, want 4", c)
	}
}

// TestLiveSupplyChainRepoScopedWorkloadImpact proves a repository-scoped
// workload key reaches every workload the repository DEFINES, an exact
// workload id still matches, a replay writes nothing, and dropping the
// repository-scoped key retracts exactly its edges.
func TestLiveSupplyChainRepoScopedWorkloadImpact(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	repoID := "repository:r_" + f.suffix
	f.exec.exec(t, `MERGE (r:Repository {id: $repo})
MERGE (w1:Workload {id: 'workload:' + $repo + ':api-' + $s}) SET w1.repo_id = $repo
MERGE (w2:Workload {id: 'workload:' + $repo + ':worker-' + $s}) SET w2.repo_id = $repo
MERGE (r)-[:DEFINES]->(w1) MERGE (r)-[:DEFINES]->(w2)`, map[string]any{"repo": repoID, "s": f.suffix})
	countWorkloadEdges := func() int64 {
		return f.count(t, `MATCH (w:Workload)-[e:AFFECTED_BY_WORKLOAD]->(g:AdvisoryGroup) WHERE w.id ENDS WITH $s AND g.id ENDS WITH $s RETURN count(e) AS c`)
	}

	group := advisorygroup.Group{ID: f.group, WorkloadIDs: []string{"workload:" + repoID, f.workload, "workload:repository:r_absent" + f.suffix}}
	got, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group)
	if err != nil || got.EdgesCreated != 3 {
		t.Fatalf("impact = %#v, %v; want two repo-scoped and one exact workload edge", got, err)
	}
	if c := countWorkloadEdges(); c != 3 {
		t.Fatalf("workload edges = %d, want 3", c)
	}
	if replay, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || replay != (advisorygroup.WriteStats{}) {
		t.Fatalf("replay = %#v, %v", replay, err)
	}
	if n := f.count(t, `MATCH (r:Repository) WHERE r.id = 'repository:r_absent' + $s RETURN count(r) AS c`); n != 0 {
		t.Fatal("an absent repository was fabricated")
	}

	group.WorkloadIDs = []string{f.workload}
	if got, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || got.EdgesDeleted != 2 || got.EdgesCreated != 0 {
		t.Fatalf("repo-scoped retract = %#v, %v", got, err)
	}
	if c := countWorkloadEdges(); c != 1 {
		t.Fatalf("workload edges after retract = %d, want the exact one", c)
	}
}

// TestLiveSupplyChainAlertCanonicalRepositoryAndRetirement proves a
// provider-scoped alert resolved to a canonical repository id gets a
// FLAGS_REPOSITORY edge to that Repository, an unresolved one gets none, and
// the repository retirement cascade (BuildRetirementWorkloadRetractStatements,
// SecurityAlert.repository_id = $repo_id) deletes the resolved alert.
func TestLiveSupplyChainAlertCanonicalRepositoryAndRetirement(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	repoID := "repository:r_" + f.suffix
	f.exec.exec(t, `MERGE (:Repository {id: $repo})`, map[string]any{"repo": repoID})
	providerRepo := "security-alert:github:example-org/api-" + f.suffix
	alert := func(key, repo string) facts.Envelope {
		return facts.Envelope{
			FactID: "fact-" + key, FactKind: facts.SecurityAlertRepositoryAlertFactKind, ScopeID: "scope-" + f.suffix, GenerationID: "gen",
			FencingToken: 1, ObservedAt: time.Unix(100, 0),
			Payload: map[string]any{"provider": "github", "repository_id": repo, "provider_alert_id": key, "severity": "high"},
		}
	}
	write, stats := graphmodel.BuildSecurityAlertGraph(graphmodel.SecurityAlertInput{
		ScopeID: "scope-" + f.suffix, GenerationID: "gen",
		Envelopes: []facts.Envelope{alert("resolved-"+f.suffix, providerRepo), alert("unresolved-"+f.suffix, "security-alert:github:example-org/gone-"+f.suffix)},
		ResolveRepository: func(id, _ string) graphmodel.RepositoryResolution {
			if id == providerRepo {
				return graphmodel.RepositoryResolution{RepositoryID: repoID, Outcome: graphmodel.RepositoryResolved}
			}
			return graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}
		},
	})
	if stats.UnresolvedSkipped != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	got, err := f.writer.WriteSecurityAlertGraph(ctx, write)
	if err != nil || got.NodesCreated != 2 || got.EdgesCreated != 1 {
		t.Fatalf("alerts = %#v, %v; want two nodes and one FLAGS_REPOSITORY edge", got, err)
	}
	rows := f.exec.read(t, `MATCH (a:SecurityAlert)-[:FLAGS_REPOSITORY]->(r:Repository {id: $repo})
RETURN a.repository_id AS repo_id, a.provider_repository_id AS provider_repo`, map[string]any{"repo": repoID})
	if len(rows) != 1 || rows[0]["repo_id"] != repoID || rows[0]["provider_repo"] != providerRepo {
		t.Fatalf("FLAGS_REPOSITORY rows = %v", rows)
	}

	stmts, err := cypherretirement.BuildRetirementWorkloadRetractStatements(repoID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range stmts {
		if err := f.exec.Execute(ctx, stmt); err != nil {
			t.Fatalf("retirement %q: %v", stmt.Cypher, err)
		}
	}
	if n := f.count(t, `MATCH (a:SecurityAlert) WHERE a.id ENDS WITH $s AND a.id CONTAINS ':resolved-' RETURN count(a) AS c`); n != 0 {
		t.Fatalf("resolved alert survived its repository's retirement: %d", n)
	}
	if n := f.count(t, `MATCH (a:SecurityAlert) WHERE a.id ENDS WITH $s AND a.id CONTAINS ':unresolved-' RETURN count(a) AS c`); n != 1 {
		t.Fatalf("an alert of another repository was retired: %d", n)
	}
}
