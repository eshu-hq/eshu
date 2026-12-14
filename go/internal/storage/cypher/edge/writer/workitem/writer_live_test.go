// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package workitem

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// The live proofs drive the production Writer against Neo4j (#12263). Run:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:<port> ESHU_LIVE_GRAPH_BACKEND=neo4j \
//	  go test -race -tags live_nornicdb_answer_truth ./internal/storage/cypher/edge/writer/workitem \
//	  -run '^TestLiveWorkItem' -count=1 -v
//
// The TRACKED_BY claim proofs live in writer_tracking_live_test.go.
//
// Each test applies the production schema first, so the uid and repository
// id constraints are what enforce one node per id.

// liveExecutor is a Bolt executor that mirrors the production seam: Execute
// reports write counters to the context's collector, and ExecuteCountedWrite
// also reads the fence-rejected MatchedCountColumn the writer relies on.
type liveExecutor struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

// report forwards one statement's counters to the context's write-counts
// collector, the way the production Bolt seam does.
func report(ctx context.Context, stmt sourcecypher.Statement, c neo4jdriver.Counters) {
	sourcecypher.WriteCountsCollectorFromContext(ctx).Add(sourcecypher.WriteCountEntry{
		Cypher: stmt.Cypher, Parameters: stmt.Parameters,
		Counters: sourcecypher.WriteCounters{
			NodesCreated: int64(c.NodesCreated()), NodesDeleted: int64(c.NodesDeleted()),
			RelationshipsCreated: int64(c.RelationshipsCreated()), RelationshipsDeleted: int64(c.RelationshipsDeleted()),
			PropertiesSet: int64(c.PropertiesSet()),
		},
	})
}

// Execute runs one statement and reports its counters.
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
	report(ctx, stmt, summary.Counters())
	return nil
}

// ExecuteCountedWrite runs a statement that returns exactly one
// MatchedCountColumn row and reports that count plus the write counters.
func (e *liveExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return 0, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return 0, err
	}
	if len(records) != 1 {
		return 0, fmt.Errorf("counted write returned %d rows, want 1", len(records))
	}
	value, ok := records[0].Get(sourcecypher.MatchedCountColumn)
	if !ok {
		return 0, fmt.Errorf("counted write did not return %q", sourcecypher.MatchedCountColumn)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		return 0, err
	}
	report(ctx, stmt, summary.Counters())
	return value.(int64), nil
}

// exec runs one statement and fails the test on error.
func (e *liveExecutor) exec(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	if err := e.Execute(context.Background(), sourcecypher.Statement{Cypher: cypher, Parameters: params}); err != nil {
		t.Fatalf("exec %q: %v", cypher, err)
	}
}

// count runs a read statement returning one integer column named c.
func (e *liveExecutor) count(t *testing.T, cypher string, params map[string]any) int64 {
	t.Helper()
	ctx := context.Background()
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("read %q: %v", cypher, err)
	}
	records, err := result.Collect(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("collect %q: %d rows, err %v", cypher, len(records), err)
	}
	return records[0].AsMap()["c"].(int64)
}

// liveFixture holds the run-unique ids one test seeded.
type liveFixture struct {
	exec    *liveExecutor
	writer  *Writer
	scope   string
	repo    string
	keyA    string
	keyB    string
	uidA    string
	uidB    string
	fenceAt time.Time
	// incidentUIDs are the Incident nodes a tracking proof seeded.
	incidentUIDs []string
}

// openLive connects to ESHU_NEO4J_URI, applies the WorkItem, Repository, and
// Incident schema statements, seeds one Repository, and registers cleanup.
func openLive(t *testing.T) liveFixture {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live work item graph proof")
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
		if strings.Contains(stmt, ":WorkItem)") || strings.Contains(stmt, ":Repository)") || strings.Contains(stmt, ":Incident)") || strings.Contains(stmt, ":DocumentationDocument)") {
			e.exec(t, stmt, nil)
		}
	}
	s := fmt.Sprintf("%d", time.Now().UnixNano())
	f := liveFixture{
		exec: e, writer: NewWorkItemGraphWriter(e, 2), scope: "scope-" + s, repo: "repo-" + s,
		keyA: "LIVE-A-" + s, keyB: "LIVE-B-" + s, fenceAt: time.Unix(100, 0),
		uidA: graphmodel.NodeUID("scope-"+s, "jira", "a-"+s),
		uidB: graphmodel.NodeUID("scope-"+s, "jira", "b-"+s),
	}
	e.exec(t, `MERGE (:Repository {id: $repo})`, map[string]any{"repo": f.repo})
	t.Cleanup(func() {
		_ = e.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (n) WHERE n.scope_id = $scope OR n.id = $repo DETACH DELETE n`,
			Parameters: map[string]any{"scope": f.scope, "repo": f.repo},
		})
	})
	return f
}

// node builds one WorkItem node at the given fence token.
func (f liveFixture) node(uid, key string, token int64, edges ...graphmodel.Edge) graphmodel.Node {
	return graphmodel.Node{
		UID: uid, Provider: "jira", Key: key,
		Fence:         graphmodel.Fence{Token: token, ObservedAt: f.fenceAt},
		Properties:    map[string]any{"work_item_key": key, "provider": "jira", "parent_key": "", "title": "live " + key},
		RepositoryIDs: []string{f.repo},
		Edges:         edges,
	}
}

// write builds one scope write in generation "gen-1".
func (f liveFixture) write(nodes []graphmodel.Node, dels ...graphmodel.Deletion) graphmodel.Write {
	return graphmodel.Write{ScopeID: f.scope, GenerationID: "gen-1", Nodes: nodes, Deletions: dels}
}

// del builds a tombstone that carries the write's generation and the given token.
func (f liveFixture) del(uid string, token int64) graphmodel.Deletion {
	return graphmodel.Deletion{UID: uid, Fence: graphmodel.Fence{Token: token, ObservedAt: f.fenceAt}}
}

// workItems counts this scope's WorkItem nodes with the uid.
func (f liveFixture) workItems(t *testing.T, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (n:WorkItem {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": uid})
}

// edges counts relationships of one type that leave the WorkItem uid.
func (f liveFixture) edges(t *testing.T, rel, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (:WorkItem {uid: $uid})-[e:`+rel+`]->() RETURN count(e) AS c`, map[string]any{"uid": uid})
}

// TestLiveWorkItemTombstoneDeletesNodeAndEdgesBehindFence proves the
// retractable_node:WorkItem delta tombstone (#12263): an older-fence tombstone
// leaves the node and its edges in place and is counted as fence-rejected, a
// not-older tombstone DETACH DELETEs the node with every edge on it, an
// unrelated WorkItem and the Repository survive, and a replay writes nothing.
func TestLiveWorkItemTombstoneDeletesNodeAndEdgesBehindFence(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	// Jira reports one link on both ends: A blocks B outward, B is blocked by A
	// inward. Both reports land on one BLOCKS edge, and B's inbound keep list
	// is what stops B's retract from removing it.
	blocksB := graphmodel.Edge{Type: graphmodel.RelBlocks, Direction: graphmodel.Outbound, TargetKey: f.keyB}
	blockedByA := graphmodel.Edge{Type: graphmodel.RelBlocks, Direction: graphmodel.Inbound, TargetKey: f.keyA}
	created, err := f.writer.WriteWorkItemGraph(ctx, f.write([]graphmodel.Node{
		f.node(f.uidA, f.keyA, 5, blocksB),
		f.node(f.uidB, f.keyB, 5, blockedByA),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if created.NodesCreated != 2 || created.EdgesCreated != 3 {
		t.Fatalf("create = %#v, want 2 nodes and 3 edges (two LINKED_TO_REPO, one BLOCKS)", created)
	}
	if f.edges(t, "LINKED_TO_REPO", f.uidA) != 1 || f.edges(t, "BLOCKS", f.uidA) != 1 {
		t.Fatal("work item A must own its LINKED_TO_REPO and BLOCKS edges before the tombstone")
	}

	// A tombstone with an older fence token must not delete the newer node.
	stale, err := f.writer.WriteWorkItemGraph(ctx, f.write(nil, f.del(f.uidA, 4)))
	if err != nil {
		t.Fatal(err)
	}
	if stale.NodesDeleted != 0 || stale.EdgesDeleted != 0 || stale.FenceRejected != 1 {
		t.Fatalf("older tombstone = %#v, want zero deletes and one fence rejection", stale)
	}
	if f.workItems(t, f.uidA) != 1 || f.edges(t, "LINKED_TO_REPO", f.uidA) != 1 || f.edges(t, "BLOCKS", f.uidA) != 1 {
		t.Fatal("an older tombstone removed the newer work item or its edges")
	}

	// A tombstone at the stored fence is admitted: node and edges go.
	deleted, err := f.writer.WriteWorkItemGraph(ctx, f.write(nil, f.del(f.uidA, 5)))
	if err != nil {
		t.Fatal(err)
	}
	if deleted.NodesDeleted != 1 || deleted.EdgesDeleted != 2 || deleted.FenceRejected != 0 {
		t.Fatalf("tombstone = %#v, want one node and two edges deleted", deleted)
	}
	if f.workItems(t, f.uidA) != 0 {
		t.Fatal("tombstoned work item A still exists")
	}
	if n := f.exec.count(t, `MATCH ()-[e:BLOCKS]->(:WorkItem {uid: $uid}) RETURN count(e) AS c`, map[string]any{"uid": f.uidB}); n != 0 {
		t.Fatalf("BLOCKS edge into B survived the tombstone of A: %d", n)
	}

	// The unrelated work item and the shared Repository survive.
	if f.workItems(t, f.uidB) != 1 || f.edges(t, "LINKED_TO_REPO", f.uidB) != 1 {
		t.Fatal("an unrelated work item or its LINKED_TO_REPO edge was removed")
	}
	if n := f.exec.count(t, `MATCH (r:Repository {id: $repo}) RETURN count(r) AS c`, map[string]any{"repo": f.repo}); n != 1 {
		t.Fatalf("Repository count = %d, the tombstone must not delete the anchor", n)
	}

	// Replaying the tombstone for an already-deleted node writes nothing.
	replay, err := f.writer.WriteWorkItemGraph(ctx, f.write(nil, f.del(f.uidA, 5)))
	if err != nil {
		t.Fatal(err)
	}
	if replay != (graphmodel.WriteStats{}) {
		t.Fatalf("replay = %#v, want zero writes", replay)
	}
}
