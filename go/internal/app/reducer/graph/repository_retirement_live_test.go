// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package graph

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	codeevidencewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	incidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	provenancewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/provenance"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

type liveTaintLedger struct {
	uids []string
}

func (l liveTaintLedger) ListNodeUIDsForScopes(context.Context, string, []string) ([]string, error) {
	return l.uids, nil
}

// liveGraphStore is the in-memory GraphStore the stage proofs drive:
// the Postgres lease/cursor semantics are proven separately against
// live PG18 (TestAdvanceGraphCursorLive); here only the graph truth
// matters.
type liveGraphStore struct{ cursors []int }

func (s *liveGraphStore) AdvanceGraphCursor(_ context.Context, _, _ string, _ int64, _ string, cursor int, _ string, _ int64) error {
	s.cursors = append(s.cursors, cursor)
	return nil
}

func (s *liveGraphStore) AdvancePhase(context.Context, string, string, int64, string, string) error {
	return nil
}

func retirementLiveEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

// TestRepositoryRetirementGraphStagesLive is the #10822 S3 live proof:
// GraphRetractStage + CensusStage, wired through the production
// adapter and writers, empty a retired repository's graph (edges,
// canonical File/Directory/Function, Parameters, the G5w repo-anchored
// cascade, and the G5s scope-owned documents), demote its Repository
// node while preserving a live repository's incoming edge, leave the
// live and nested repositories untouched, skip G5p for a shared root,
// and fail closed on seeded residue.
func TestRepositoryRetirementGraphStagesLive(t *testing.T) {
	uri := retirementLiveEnv("ESHU_CYPHER_BOLT_DSN", "NEO4J_URI", "ESHU_NEO4J_URI")
	if uri == "" {
		t.Skip("set ESHU_CYPHER_BOLT_DSN (or NEO4J_URI) to run the retirement graph stage live proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	user := retirementLiveEnv("NEO4J_USERNAME", "ESHU_NEO4J_USERNAME", "ESHU_NEO4J_USER")
	pass := retirementLiveEnv("NEO4J_PASSWORD", "ESHU_NEO4J_PASSWORD")
	auth := neo4jdriver.NoAuth()
	if user != "" {
		auth = neo4jdriver.BasicAuth(user, pass, "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, auth)
	if err != nil {
		t.Fatalf("open Bolt driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Bolt connectivity: %v", err)
	}
	database := retirementLiveEnv("ESHU_NEO4J_DATABASE", "ESHU_CYPHER_BOLT_DATABASE")
	if database == "" {
		database = "neo4j"
	}
	if database != "neo4j" {
		// Neo4j is the canonical graph backend; the live-backend
		// runner's other leg resolves a different database name.
		t.Skip("neo4j database required; this proof is Neo4j-only")
	}
	bolt := Neo4jSessionRunner{Driver: driver, DatabaseName: database, TxTimeout: 30 * time.Second}
	executor := NewReducerNeo4jExecutor(bolt, nil)
	edgeWriter := edgewriter.NewEdgeWriter(executor, 0)
	deps := graphadapter.Deps{
		EdgeWriter:      edgeWriter,
		Executor:        executor,
		Reader:          bolt,
		SemanticWriter:  entity.NewSemanticEntityWriterWithCanonicalNodeRowsLegacyOrder(executor, 0),
		TaintWriter:     codeevidencewriter.NewCodeTaintEvidenceWriter(executor, 0),
		TaintLedger:     liveTaintLedger{}, // filled per-tag below
		GenericNode:     generic.NewGenericNodeWriterWithDialect(executor, 0, search.Off),
		GenericEdge:     generic.NewGenericEdgeWriter(executor, 0),
		IncidentRouting: incidentwriter.NewIncidentRoutingEvidenceWriter(executor, 0),
		Provenance:      provenancewriter.NewProvenanceEdgeWriter(executor, 0),
		Platform:        cloud.NewInfrastructurePlatformMaterializer(NewReducerCypherExecutor(bolt, nil)),
		SharedEvidence:  "finalization/workloads",
	}

	tag := fmt.Sprintf("s3-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_ = bolt.RunCypher(context.Background(),
			`MATCH (n {test_tag: $tag}) DETACH DELETE n`, map[string]any{"tag": tag})
	})
	run := func(cypher string, params map[string]any) {
		t.Helper()
		if params == nil {
			params = map[string]any{}
		}
		params["tag"] = tag
		if err := bolt.RunCypher(ctx, cypher, params); err != nil {
			t.Fatalf("seed %.60q: %v", cypher, err)
		}
	}
	count := func(cypher string, params map[string]any) int64 {
		t.Helper()
		rows, err := bolt.Run(ctx, cypher, params)
		if err != nil {
			t.Fatalf("count %.60q: %v", cypher, err)
		}
		if len(rows) == 0 {
			t.Fatalf("count %.60q: no rows", cypher)
		}
		switch n := rows[0]["c"].(type) {
		case int64:
			return n
		case int:
			return int64(n)
		default:
			t.Fatalf("count %.60q: c has type %T", cypher, rows[0]["c"])
			return -1
		}
	}

	repoRetired := "repo-" + tag + "-retired"
	repoLive := "repo-" + tag + "-live"
	repoNested := "repo-" + tag + "-nested"
	root := "/s3/" + tag + "/retired"
	rootLive := "/s3/" + tag + "/live"
	rootNested := root + "/nested"
	scopeRetired := "scope-" + tag + "-retired"
	scopeLive := "scope-" + tag + "-live"
	taintUID := "taint-" + tag
	deps.TaintLedger = liveTaintLedger{uids: []string{taintUID}}
	port := graphadapter.New(deps)

	// Seed the retired repository's full shape plus live/nested peers,
	// including production reducer/documentation, projection/package-consumption,
	// and projection/manifest-dependencies evidence sources.
	run(`CREATE (r:Repository {id: $repo, path: $root, evidence_source: 'projector/canonical', scope_id: $scope, generation_id: 'gen-1', test_tag: $tag})
CREATE (l:Repository {id: $live, path: $lroot, evidence_source: 'projector/canonical', scope_id: $lscope, generation_id: 'gen-1', test_tag: $tag})
CREATE (n:Repository {id: $nested, path: $nroot, evidence_source: 'projector/canonical', scope_id: $nscope, generation_id: 'gen-1', test_tag: $tag})
CREATE (f:File {path: $root + '/a.go', repo_id: $repo, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (lf:File {path: $lroot + '/b.go', repo_id: $live, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (d:Directory {path: $root, repo_id: $repo, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (fn:Function {uid: $fnuid, path: $root + '/a.go', repo_id: $repo, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (lfn:Function {uid: $lfnuid, path: $lroot + '/b.go', repo_id: $live, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (p:Parameter {uid: $puid, path: $root + '/a.go', evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (np:Parameter {uid: $npuid, path: $nroot + '/c.go', evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (lp:Parameter {uid: $lpuid, path: $lroot + '/b.go', evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (r)-[:REPO_CONTAINS]->(f)
CREATE (l)-[:REPO_CONTAINS]->(lf)
CREATE (r)-[:DEPENDS_ON {evidence_source: 'resolver/cross-repo'}]->(l)
CREATE (r)-[:DEPENDS_ON {evidence_source: 'projection/package-consumption'}]->(l)
CREATE (r)-[:DEPENDS_ON {evidence_source: 'projection/manifest-dependencies'}]->(l)
CREATE (l)-[:DEPENDS_ON {evidence_source: 'resolver/cross-repo'}]->(r)
CREATE (fn)-[:CALLS {evidence_source: 'parser/code-calls'}]->(lfn)`,
		map[string]any{
			"repo": repoRetired, "live": repoLive, "nested": repoNested,
			"root": root, "lroot": rootLive, "nroot": rootNested,
			"scope": scopeRetired, "lscope": scopeLive, "nscope": "scope-" + tag + "-nested",
			"fnuid": "fn-" + tag, "lfnuid": "lfn-" + tag,
			"puid": "p-" + tag, "npuid": "np-" + tag, "lpuid": "lp-" + tag,
		})
	run(`CREATE (w:Workload {uid: $uid, repo_id: $repo, test_tag: $tag})
CREATE (i:WorkloadInstance {uid: $uid + '-i', repo_id: $repo, test_tag: $tag})
CREATE (e:Endpoint {uid: $uid + '-e', path: '/x', repo_id: $repo, test_tag: $tag})
CREATE (cr:CIRun {uid: $uid + '-cr', repository_id: $repo, test_tag: $tag})
CREATE (cd:CIDeployment {uid: $uid + '-cd', repository_id: $repo, test_tag: $tag})
CREATE (sa:SecurityAlert {uid: $uid + '-sa', repository_id: $repo, test_tag: $tag})
CREATE (doc:DocumentationDocument {uid: $uid + '-doc', scope_id: $scope, evidence_source: $docevidence, test_tag: $tag})
CREATE (docSec:DocumentationSection {uid: $uid + '-docsec', scope_id: $scope, test_tag: $tag})
CREATE (ldoc:DocumentationDocument {uid: $uid + '-ldoc', scope_id: $lscope, evidence_source: $docevidence, test_tag: $tag})
CREATE (te:CodeTaintEvidence {uid: $tuid, scope_id: $scope, evidence_source: 'reducer/code-taint', test_tag: $tag})
WITH docSec, e
MATCH (r:Repository {id: $repo})
CREATE (docSec)-[:DOCUMENTS_REPO {scope_id: $scope, evidence_source: 'reducer/documentation'}]->(r)
WITH e
MATCH (fn:Function {uid: $fnuid}) CREATE (fn)-[:HANDLES_ROUTE {evidence_source: 'finalization/workloads'}]->(e)`,
		map[string]any{
			"uid": "w-" + tag, "repo": repoRetired, "scope": scopeRetired,
			"lscope": scopeLive, "docevidence": docgraph.EvidenceSourceDocument,
			"tuid": taintUID, "fnuid": "fn-" + tag,
		})

	store := &liveGraphStore{}
	rec := &pgretirement.ClaimedRetirement{
		RetirementID: "rr_" + tag, RepoID: repoRetired, Phase: "graph_retract",
		GraphScopeIDs: []string{scopeRetired}, GraphRepoRoot: root,
		LeaseOwner: "live", LeaseEpoch: 1,
	}
	graphStage := &retirementrunner.GraphRetractStage{Store: store, Port: port}
	if err := graphStage.Run(ctx, rec); err != nil {
		t.Fatalf("GraphRetractStage live: %v", err)
	}
	if rec.Phase != "census" || len(store.cursors) != len(retirementrunner.GraphRetractSteps()) {
		t.Fatalf("after retract phase=%s cursors=%v", rec.Phase, store.cursors)
	}
	censusStage := &retirementrunner.CensusStage{Store: store, Port: port}
	if err := censusStage.Run(ctx, rec); err != nil {
		t.Fatalf("CensusStage live: %v", err)
	}
	if rec.Phase != "purge" {
		t.Fatalf("after census phase=%s, want purge", rec.Phase)
	}

	// Retired repo: nothing carries its id; Repository demoted, not
	// deleted; the live repo's incoming edge survives.
	if c := count(`MATCH (n {test_tag: $tag}) WHERE n.repo_id = $repo OR n.repository_id = $repo RETURN count(n) AS c`,
		map[string]any{"tag": tag, "repo": repoRetired}); c != 0 {
		t.Fatalf("retired repo-anchored nodes remain: %d", c)
	}
	if c := count(`MATCH (n:DocumentationDocument {test_tag: $tag}) WHERE n.scope_id = $scope RETURN count(n) AS c`,
		map[string]any{"tag": tag, "scope": scopeRetired}); c != 0 {
		t.Fatalf("retired DocumentationDocument remains: %d", c)
	}
	if c := count(`MATCH (:DocumentationSection {test_tag: $tag})-[rel:DOCUMENTS_REPO]->(r:Repository {id: $repo}) RETURN count(rel) AS c`,
		map[string]any{"tag": tag, "repo": repoRetired}); c != 0 {
		t.Fatalf("retired DOCUMENTS_REPO edge remains: %d", c)
	}
	if c := count(`MATCH (n:CodeTaintEvidence {uid: $tuid}) RETURN count(n) AS c`,
		map[string]any{"tuid": taintUID}); c != 0 {
		t.Fatalf("taint evidence node remains: %d", c)
	}
	if c := count(`MATCH (p:Parameter {uid: $puid}) RETURN count(p) AS c`, map[string]any{"puid": "p-" + tag}); c != 0 {
		t.Fatalf("retired Parameter remains: %d", c)
	}
	rows, err := bolt.Run(ctx, `MATCH (r:Repository {id: $repo}) RETURN r.evidence_source AS src, r.path AS p`, map[string]any{"repo": repoRetired})
	if err != nil || len(rows) != 1 || rows[0]["src"] != "retirement/repository" || rows[0]["p"] != nil {
		t.Fatalf("demoted Repository = %v, %v; want retirement/repository with null path", rows, err)
	}
	if c := count(`MATCH (l:Repository {id: $live})-[rel]->(r:Repository {id: $repo}) RETURN count(rel) AS c`,
		map[string]any{"live": repoLive, "repo": repoRetired}); c != 1 {
		t.Fatalf("live incoming edge to demoted Repository = %d, want 1 preserved", c)
	}
	if c := count(`MATCH (r:Repository {id: $repo})-[rel]->() RETURN count(rel) AS c`,
		map[string]any{"repo": repoRetired}); c != 0 {
		t.Fatalf("retired Repository outgoing edges remain: %d", c)
	}
	// Live + nested peers untouched.
	if c := count(`MATCH (n {test_tag: $tag}) WHERE n.repo_id = $live RETURN count(n) AS c`,
		map[string]any{"tag": tag, "live": repoLive}); c != 2 {
		t.Fatalf("live repo nodes = %d, want File+Function intact", c)
	}
	if c := count(`MATCH (p:Parameter {test_tag: $tag}) RETURN count(p) AS c`, map[string]any{"tag": tag}); c != 2 {
		t.Fatalf("Parameters left = %d, want live + nested only", c)
	}
	if c := count(`MATCH (n:DocumentationDocument {test_tag: $tag}) WHERE n.scope_id = $scope RETURN count(n) AS c`,
		map[string]any{"tag": tag, "scope": scopeLive}); c != 1 {
		t.Fatalf("live DocumentationDocument = %d, want 1", c)
	}

	// Shared root: a retired repo nested under a live repo's root skips
	// G5p, the live repo's Parameters survive, and the census still
	// advances (parameter arm excluded).
	repoShared := "repo-" + tag + "-shared-retired"
	rootSharedChild := rootLive + "/child"
	scopeShared := "scope-" + tag + "-shared"
	run(`CREATE (r:Repository {id: $repo, path: $root, evidence_source: 'projector/canonical', scope_id: $scope, generation_id: 'gen-1', test_tag: $tag})
CREATE (f:File {path: $root + '/s.go', repo_id: $repo, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})
CREATE (r)-[:REPO_CONTAINS]->(f)`,
		map[string]any{"repo": repoShared, "root": rootSharedChild, "scope": scopeShared})
	recShared := &pgretirement.ClaimedRetirement{
		RetirementID: "rr_shared_" + tag, RepoID: repoShared, Phase: "graph_retract",
		GraphScopeIDs: []string{scopeShared}, GraphRepoRoot: rootSharedChild,
		LeaseOwner: "live", LeaseEpoch: 1,
	}
	if err := graphStage.Run(ctx, recShared); err != nil {
		t.Fatalf("shared-root GraphRetractStage live: %v", err)
	}
	if recShared.RowsDeleted[pgretirement.ParameterRetractSkippedKey] != 1 {
		t.Fatalf("shared-root skip flag = %v, want 1", recShared.RowsDeleted)
	}
	if err := censusStage.Run(ctx, recShared); err != nil {
		t.Fatalf("shared-root CensusStage live: %v", err)
	}
	if recShared.Phase != "purge" {
		t.Fatalf("shared-root phase = %s, want purge", recShared.Phase)
	}
	if c := count(`MATCH (p:Parameter {uid: $lpuid}) RETURN count(p) AS c`, map[string]any{"lpuid": "lp-" + tag}); c != 1 {
		t.Fatalf("live Parameter after shared-root retirement = %d, want 1", c)
	}

	// Seeded residue fails the census closed naming the arm.
	repoResidue := "repo-" + tag + "-residue"
	run(`CREATE (f:File {path: $path, repo_id: $repo, evidence_source: 'projector/canonical', generation_id: 'gen-1', test_tag: $tag})`,
		map[string]any{"path": "/s3/" + tag + "/residue/x.go", "repo": repoResidue})
	recResidue := &pgretirement.ClaimedRetirement{
		RetirementID: "rr_res_" + tag, RepoID: repoResidue, Phase: "census",
		GraphScopeIDs: []string{"scope-" + tag + "-residue"}, GraphRepoRoot: "/s3/" + tag + "/residue",
		LeaseOwner: "live", LeaseEpoch: 1,
	}
	var failErr *retirementrunner.FailError
	err = censusStage.Run(ctx, recResidue)
	if !errors.As(err, &failErr) || failErr.FailureClass != retirementrunner.FailureClassGraphResidue ||
		!strings.Contains(string(failErr.Details), `"file_residue":1`) {
		t.Fatalf("residue census err = %v details=%s, want graph_residue_remaining with file_residue:1", err, failErr)
	}
}
