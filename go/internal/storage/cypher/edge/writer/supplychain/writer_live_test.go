// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package supplychain

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// The live proofs drive the production Writer against Neo4j (#12258). Run:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:<port> ESHU_LIVE_GRAPH_BACKEND=neo4j \
//	  go test -race -tags live_neo4j_answer_truth ./internal/storage/cypher/edge/writer/supplychain \
//	  -run '^TestLiveSupplyChain' -count=1 -v
//
// Each test applies the production schema first, so the id constraints are
// what enforce one node per id.

type liveExecutor struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

// Execute runs one statement and reports its counters to the context's
// write-counts collector, the way the production Bolt seam does.
func (e *liveExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		return err
	}
	c := summary.Counters()
	sourcecypher.WriteCountsCollectorFromContext(ctx).Add(sourcecypher.WriteCountEntry{
		Cypher: stmt.Cypher, Parameters: stmt.Parameters,
		Counters: sourcecypher.WriteCounters{
			NodesCreated: int64(c.NodesCreated()), NodesDeleted: int64(c.NodesDeleted()),
			RelationshipsCreated: int64(c.RelationshipsCreated()), RelationshipsDeleted: int64(c.RelationshipsDeleted()),
			PropertiesSet: int64(c.PropertiesSet()),
		},
	})
	return nil
}

func (e *liveExecutor) read(t *testing.T, cypher string, params map[string]any) []map[string]any {
	t.Helper()
	ctx := context.Background()
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("read %q: %v", cypher, err)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		out = append(out, r.AsMap())
	}
	return out
}

func (e *liveExecutor) exec(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	if err := e.Execute(context.Background(), sourcecypher.Statement{Cypher: cypher, Parameters: params}); err != nil {
		t.Fatalf("exec %q: %v", cypher, err)
	}
}

// liveFixture seeds run-unique anchors and returns the executor and ids.
type liveFixture struct {
	exec                       *liveExecutor
	writer                     *Writer
	suffix, digestA, digestB   string
	repo, env, group, workload string
	pkg, ambiguousPkg          string
}

func openLive(t *testing.T) liveFixture {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live supply-chain graph proof")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	e := &liveExecutor{driver: driver, database: database}
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	for _, stmt := range stmts {
		for _, label := range []string{
			":SBOMDocument)", ":Attestation)", ":CIRun)", ":CIDeployment)", ":SecurityAlert)",
			":AdvisoryGroup)", ":ContainerImage)", ":ContainerImageIndex)", ":Package)", ":PackageVersion)", ":Repository)", ":Environment)", ":Workload)",
		} {
			if strings.Contains(stmt, label) {
				e.exec(t, stmt, nil)
				break
			}
		}
	}
	s := fmt.Sprintf("%d", time.Now().UnixNano())
	f := liveFixture{
		exec: e, writer: NewEvidenceGraphWriter(e, 2), suffix: s,
		digestA: "sha256:" + strings.Repeat("a", 48) + s[len(s)-16:],
		digestB: "sha256:" + strings.Repeat("b", 48) + s[len(s)-16:],
		repo:    "repo-" + s, env: "env-" + s, group: "CVE-2026-" + s, workload: "workload-" + s,
		pkg: "pkg:npm/live-" + s, ambiguousPkg: "pkg:npm/amb-" + s,
	}
	e.exec(t, `MERGE (:ContainerImage {digest: $a}) MERGE (:ContainerImage {digest: $b})
MERGE (:Repository {id: $repo}) MERGE (:Environment {name: $env}) MERGE (:AdvisoryGroup {id: $group})
MERGE (:Workload {id: $workload}) MERGE (:Package {uid: $pkg})
MERGE (:PackageVersion {uid: $pkg + '@1', package_id: $pkg, version: '1'})
MERGE (:PackageVersion {uid: $amb + '@1a', package_id: $amb, version: '1'})
MERGE (:PackageVersion {uid: $amb + '@1b', package_id: $amb, version: '1'})`, map[string]any{
		"a": f.digestA, "b": f.digestB, "repo": f.repo, "env": f.env, "group": f.group,
		"workload": f.workload, "pkg": f.pkg, "amb": f.ambiguousPkg,
	})
	t.Cleanup(func() {
		_ = e.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n) WHERE n.id ENDS WITH $s OR n.digest ENDS WITH $tail OR n.uid STARTS WITH $pkg OR n.uid STARTS WITH $amb
OR n.name = $env OR (n.scope_id = $scope) DETACH DELETE n`,
			Parameters: map[string]any{"s": s, "tail": s[len(s)-16:], "pkg": f.pkg, "amb": f.ambiguousPkg, "env": f.env, "scope": "scope-" + s},
		})
	})
	return f
}

func (f liveFixture) count(t *testing.T, cypher string) int64 {
	t.Helper()
	rows := f.exec.read(t, cypher, map[string]any{"s": f.suffix, "a": f.digestA, "b": f.digestB})
	return rows[0]["c"].(int64)
}

func (f liveFixture) sbom(token int64, digest string, complete bool, edges ...graphmodel.Edge) graphmodel.Write {
	all := []graphmodel.Edge{}
	if digest != "" {
		all = append(all, graphmodel.Edge{Type: graphmodel.RelHasSBOM, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: digest})
	}
	all = append(all, edges...)
	var subject any
	if digest != "" {
		subject = digest
	}
	return graphmodel.Write{
		Family: graphmodel.FamilySBOMAttestation, ScopeID: "scope-" + f.suffix, GenerationID: "gen",
		Nodes: []graphmodel.Node{{
			Label: graphmodel.LabelSBOMDocument, ID: "doc-" + f.suffix, ComponentsComplete: complete,
			Fence:      graphmodel.Fence{Token: token, ObservedAt: time.Unix(100, 0)},
			Properties: map[string]any{"subject_digest": subject, "format": "cyclonedx"},
			Edges:      all,
		}},
	}
}

func (f liveFixture) component(label, key, version, digest string) graphmodel.Edge {
	return graphmodel.Edge{Type: graphmodel.RelContainsComponent, TargetLabel: label, TargetKey: key, TargetVersion: version, ViaDigest: digest}
}

const countComponents = `MATCH (:ContainerImage)-[e:CONTAINS_COMPONENT]->() WHERE e.document_id ENDS WITH $s RETURN count(e) AS c`

func TestLiveSupplyChainSBOMIdempotentRetractAndAmbiguity(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	write := f.sbom(1, f.digestA, true,
		f.component(graphmodel.AnchorPackage, f.pkg, "", f.digestA),
		f.component(graphmodel.AnchorPackageVersion, f.pkg, "1", f.digestA),
		f.component(graphmodel.AnchorPackageVersion, f.ambiguousPkg, "1", f.digestA),
		f.component(graphmodel.AnchorPackage, "pkg:npm/absent-"+f.suffix, "", f.digestA),
	)
	first, err := f.writer.WriteSBOMAttestationGraph(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	if first.NodesCreated != 1 || first.EdgesCreated != 3 {
		t.Fatalf("first write = %#v, want 1 node and 3 edges (ambiguous version and absent package fail closed)", first)
	}
	replay, err := f.writer.WriteSBOMAttestationGraph(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	if replay != (graphmodel.WriteStats{}) {
		t.Fatalf("replay = %#v, want zero writes", replay)
	}
	if n := f.count(t, `MATCH (n) WHERE n.id STARTS WITH 'doc-' AND n.id ENDS WITH $s RETURN count(n) AS c`); n != 1 {
		t.Fatalf("documents = %d, absent anchors must not fabricate nodes", n)
	}

	// Subject moves to digest B with only the Package component: every edge
	// under A and the version edge retract; B gets the HAS_SBOM and Package edge.
	moved, err := f.writer.WriteSBOMAttestationGraph(ctx, f.sbom(2, f.digestB, true, f.component(graphmodel.AnchorPackage, f.pkg, "", f.digestB)))
	if err != nil {
		t.Fatal(err)
	}
	if moved.EdgesDeleted != 3 || moved.EdgesCreated != 2 {
		t.Fatalf("moved = %#v", moved)
	}
	if c := f.count(t, `MATCH (img:ContainerImage {digest: $b})-[:HAS_SBOM]->(d) WHERE d.id ENDS WITH $s RETURN count(*) AS c`); c != 1 {
		t.Fatalf("HAS_SBOM to B = %d", c)
	}

	// An older write after a newer one changes nothing.
	stale, err := f.writer.WriteSBOMAttestationGraph(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	if stale != (graphmodel.WriteStats{FenceRejected: 1}) {
		t.Fatalf("stale write = %#v, want zero writes and one fence rejection", stale)
	}

	// Incomplete components keep the current-digest edges.
	if _, err := f.writer.WriteSBOMAttestationGraph(ctx, f.sbom(3, f.digestB, false)); err != nil {
		t.Fatal(err)
	}
	if c := f.count(t, countComponents); c != 1 {
		t.Fatalf("incomplete document must keep its component edge, got %d", c)
	}

	// The tombstone removes the node and the image-side component edges. It
	// carries the document's own generation: at an identical (observed_at,
	// token) a different generation wins only when its id is greater (#12769).
	del, err := f.writer.WriteSBOMAttestationGraph(ctx, graphmodel.Write{
		Family: graphmodel.FamilySBOMAttestation, ScopeID: "scope-" + f.suffix, GenerationID: "gen",
		Deletions: []graphmodel.Deletion{{Label: graphmodel.LabelSBOMDocument, ID: "doc-" + f.suffix, Fence: graphmodel.Fence{Token: 3, ObservedAt: time.Unix(100, 0)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if del.NodesDeleted != 1 || f.count(t, countComponents) != 0 {
		t.Fatalf("delete = %#v, components left = %d", del, f.count(t, countComponents))
	}
}

// TestLiveSupplyChainSBOMSameFenceRedecisionRetracts is the write a
// cross-scope re-decision produces (#12258 P1-4): another scope's referrer
// downgrades the document to subject_mismatch, and the document is
// re-projected under its own unchanged fence with no subject digest and no
// edge. The equal fence is admitted, and every HAS_SBOM and
// CONTAINS_COMPONENT edge it owned retracts.
func TestLiveSupplyChainSBOMSameFenceRedecisionRetracts(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	if _, err := f.writer.WriteSBOMAttestationGraph(ctx, f.sbom(5, f.digestA, true, f.component(graphmodel.AnchorPackage, f.pkg, "", f.digestA))); err != nil {
		t.Fatal(err)
	}
	if c := f.count(t, countComponents); c != 1 {
		t.Fatalf("components before = %d", c)
	}
	mismatch := f.sbom(5, "", true)
	mismatch.Nodes[0].Properties["attachment_status"] = "subject_mismatch"
	got, err := f.writer.WriteSBOMAttestationGraph(ctx, mismatch)
	if err != nil {
		t.Fatal(err)
	}
	if got.EdgesDeleted != 2 {
		t.Fatalf("redecision = %#v, want the HAS_SBOM and CONTAINS_COMPONENT edges deleted", got)
	}
	if c := f.count(t, `MATCH (:ContainerImage)-[:HAS_SBOM]->(d) WHERE d.id ENDS WITH $s RETURN count(*) AS c`); c != 0 {
		t.Fatalf("HAS_SBOM left = %d", c)
	}
	if c := f.count(t, countComponents); c != 0 {
		t.Fatalf("CONTAINS_COMPONENT left = %d", c)
	}
	if c := f.count(t, `MATCH (d:SBOMDocument) WHERE d.id ENDS WITH $s AND d.attachment_status = 'subject_mismatch' AND d.subject_digest IS NULL RETURN count(d) AS c`); c != 1 {
		t.Fatalf("re-decided document node = %d, want one mismatch node", c)
	}
}

func TestLiveSupplyChainCICDAndAlertEdges(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	fence := graphmodel.Fence{Token: 1, ObservedAt: time.Unix(100, 0)}
	cicd := graphmodel.Write{Family: graphmodel.FamilyCICD, ScopeID: "scope-" + f.suffix, GenerationID: "gen", Nodes: []graphmodel.Node{
		{Label: graphmodel.LabelCIRun, ID: "run-" + f.suffix, Fence: fence, Properties: map[string]any{"provider": "github_actions"}, Edges: []graphmodel.Edge{
			{Type: graphmodel.RelRunsPipeline, TargetLabel: graphmodel.AnchorRepository, TargetKey: f.repo},
			{Type: graphmodel.RelProducesImage, TargetLabel: graphmodel.AnchorContainerImage, TargetKey: f.digestA},
		}},
		{Label: graphmodel.LabelCIDeployment, ID: "dep-" + f.suffix, Fence: fence, Properties: map[string]any{"environment": f.env}, Edges: []graphmodel.Edge{
			{Type: graphmodel.RelRunsPipeline, TargetLabel: graphmodel.AnchorRepository, TargetKey: f.repo},
			{Type: graphmodel.RelDeployedToEnvironment, TargetLabel: graphmodel.AnchorEnvironment, TargetKey: f.env},
		}},
	}}
	got, err := f.writer.WriteCICDGraph(ctx, cicd)
	if err != nil || got.EdgesCreated != 4 || got.NodesCreated != 2 {
		t.Fatalf("cicd = %#v, %v", got, err)
	}
	if replay, err := f.writer.WriteCICDGraph(ctx, cicd); err != nil || replay != (graphmodel.WriteStats{}) {
		t.Fatalf("cicd replay = %#v, %v", replay, err)
	}
	// Same fence, run loses its image: the PRODUCES_IMAGE edge retracts.
	cicd.Nodes[0].Edges = cicd.Nodes[0].Edges[:1]
	if got, err := f.writer.WriteCICDGraph(ctx, cicd); err != nil || got.EdgesDeleted != 1 || got.EdgesCreated != 0 {
		t.Fatalf("cicd retract = %#v, %v", got, err)
	}

	alerts := graphmodel.Write{Family: graphmodel.FamilySecurityAlert, ScopeID: "scope-" + f.suffix, GenerationID: "gen", Nodes: []graphmodel.Node{{
		Label: graphmodel.LabelSecurityAlert, ID: "alert-" + f.suffix, Fence: fence,
		Properties: map[string]any{"alert_kind": "dependency", "severity": "high"},
		Edges: []graphmodel.Edge{
			{Type: graphmodel.RelFlagsRepository, TargetLabel: graphmodel.AnchorRepository, TargetKey: f.repo},
			{Type: graphmodel.RelReferencesAdvisory, TargetLabel: graphmodel.AnchorAdvisoryGroup, TargetKey: f.group},
			{Type: graphmodel.RelReferencesAdvisory, TargetLabel: graphmodel.AnchorAdvisoryGroup, TargetKey: "CVE-absent-" + f.suffix},
		},
	}}}
	if got, err := f.writer.WriteSecurityAlertGraph(ctx, alerts); err != nil || got.EdgesCreated != 2 {
		t.Fatalf("alerts = %#v, %v (absent advisory group must fail closed)", got, err)
	}
	if n := f.count(t, `MATCH (g:AdvisoryGroup) WHERE g.id STARTS WITH 'CVE-absent-' AND g.id ENDS WITH $s RETURN count(g) AS c`); n != 0 {
		t.Fatalf("an absent AdvisoryGroup was fabricated")
	}
}

func TestLiveSupplyChainImpactEdges(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	group := advisorygroup.Group{ID: f.group, ImageDigests: []string{f.digestA, f.digestB}, WorkloadIDs: []string{f.workload, "workload-absent-" + f.suffix}}
	got, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group)
	if err != nil || got.EdgesCreated != 3 {
		t.Fatalf("impact = %#v, %v", got, err)
	}
	if replay, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || replay != (advisorygroup.WriteStats{}) {
		t.Fatalf("impact replay = %#v, %v", replay, err)
	}
	group.ImageDigests = []string{f.digestB}
	group.WorkloadIDs = nil
	if got, err := f.writer.ReconcileAdvisoryGroupImpactEdges(ctx, group); err != nil || got.EdgesDeleted != 2 {
		t.Fatalf("impact retract = %#v, %v", got, err)
	}
}
