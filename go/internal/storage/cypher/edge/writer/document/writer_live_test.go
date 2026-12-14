// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package document

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// The live proofs drive the production Writer against Neo4j (#12263). Run:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:<port> ESHU_LIVE_GRAPH_BACKEND=neo4j \
//	  go test -race -tags live_nornicdb_answer_truth ./internal/storage/cypher/edge/writer/document \
//	  -run '^TestLiveDocumentation' -count=1 -v
//
// Each test applies the production schema first, so the uid constraint is
// what enforces one node per id.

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
	exec       *liveExecutor
	writer     *Writer
	suffix     string
	scope      string
	otherScope string
	fenceAt    time.Time
}

// openLive connects to ESHU_NEO4J_URI, applies the DocumentationDocument and
// AlertRule schema statements, and registers cleanup.
func openLive(t *testing.T) liveFixture {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live documentation document graph proof")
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
		if strings.Contains(stmt, ":DocumentationDocument)") || strings.Contains(stmt, ":AlertRule)") || strings.Contains(stmt, ":WorkItem)") {
			e.exec(t, stmt, nil)
		}
	}
	s := fmt.Sprintf("%d", time.Now().UnixNano())
	f := liveFixture{
		exec: e, writer: NewDocumentGraphWriter(e, 2), suffix: s,
		scope: "scope-" + s, otherScope: "other-scope-" + s, fenceAt: time.Unix(100, 0),
	}
	t.Cleanup(func() {
		_ = e.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (n) WHERE n.scope_id IN $scopes OR n.uid ENDS WITH $s DETACH DELETE n`,
			Parameters: map[string]any{"scopes": []string{f.scope, f.otherScope}, "s": s},
		})
	})
	return f
}

// uid returns the run-unique uid of the named document or alert rule.
func (f liveFixture) uid(name string) string { return name + "-" + f.suffix }

// url returns the run-unique source URL of the named document.
func (f liveFixture) url(name string) string {
	return "https://docs.example.test/" + f.suffix + "/" + name
}

// alertRule seeds an AlertRule whose runbook_url equals the named document's
// source URL, so the DOCUMENTED_IN bridge can bind it.
func (f liveFixture) alertRule(t *testing.T, name string) {
	t.Helper()
	f.exec.exec(t, `MERGE (a:AlertRule {uid: $uid}) SET a.runbook_url = $url`,
		map[string]any{"uid": f.uid("rule-" + name), "url": f.url(name)})
}

// doc builds one document at the given fence token.
func (f liveFixture) doc(name string, token int64) docgraph.Document {
	return docgraph.Document{
		UID: f.uid(name), DocumentID: "document-" + name, SourceURL: f.url(name),
		Fence:      docgraph.Fence{Token: token, ObservedAt: f.fenceAt},
		Properties: map[string]any{"document_id": "document-" + name, "title": "live " + name},
	}
}

// fence builds a fence in the write's generation at the given token.
func (f liveFixture) fence(token int64) docgraph.Fence {
	return docgraph.Fence{Token: token, ObservedAt: f.fenceAt}
}

// write builds one scope write in generation "gen-1".
func (f liveFixture) write(scope string) docgraph.Write {
	return docgraph.Write{ScopeID: scope, GenerationID: "gen-1"}
}

// documents counts DocumentationDocument nodes with the uid.
func (f liveFixture) documents(t *testing.T, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (n:DocumentationDocument {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": uid})
}

// bridges counts DOCUMENTED_IN edges into the document uid.
func (f liveFixture) bridges(t *testing.T, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (:AlertRule)-[e:DOCUMENTED_IN]->(:DocumentationDocument {uid: $uid}) RETURN count(e) AS c`, map[string]any{"uid": uid})
}

// alertRules counts AlertRule nodes with the uid.
func (f liveFixture) alertRules(t *testing.T, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (n:AlertRule {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": uid})
}

// seedDocuments writes the named documents at token 5 and asserts the
// DOCUMENTED_IN bridge bound each one's AlertRule.
func (f liveFixture) seedDocuments(t *testing.T, names ...string) {
	t.Helper()
	w := f.write(f.scope)
	for _, name := range names {
		f.alertRule(t, name)
		w.Documents = append(w.Documents, f.doc(name, 5))
	}
	got, err := f.writer.WriteDocumentGraph(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	if got.NodesCreated != len(names) || got.EdgesCreated != len(names) {
		t.Fatalf("seed = %#v, want %d nodes and %d DOCUMENTED_IN edges", got, len(names), len(names))
	}
	for _, name := range names {
		if f.documents(t, f.uid(name)) != 1 || f.bridges(t, f.uid(name)) != 1 {
			t.Fatalf("document %s must exist with its DOCUMENTED_IN edge after the seed write", name)
		}
	}
}

// TestLiveDocumentationDeletionRemovesNodeAndBridgeBehindFence proves the
// retractable_node:DocumentationDocument deletion path (#12263): an
// older-fence Deletion leaves the node and its AlertRule bridge in place and
// is counted as fence-rejected, a not-older Deletion DETACH DELETEs the node
// with the DOCUMENTED_IN edge, the AlertRule and an unrelated document
// survive, and a replay writes nothing.
func TestLiveDocumentationDeletionRemovesNodeAndBridgeBehindFence(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	f.seedDocuments(t, "a", "b")

	stale := f.write(f.scope)
	stale.Deletions = []docgraph.Deletion{{UID: f.uid("a"), Fence: f.fence(4)}}
	got, err := f.writer.WriteDocumentGraph(ctx, stale)
	if err != nil {
		t.Fatal(err)
	}
	if got.NodesDeleted != 0 || got.EdgesDeleted != 0 || got.FenceRejected != 1 {
		t.Fatalf("older deletion = %#v, want zero deletes and one fence rejection", got)
	}
	if f.documents(t, f.uid("a")) != 1 || f.bridges(t, f.uid("a")) != 1 {
		t.Fatal("an older deletion removed the newer document or its bridge")
	}

	del := f.write(f.scope)
	del.Deletions = []docgraph.Deletion{{UID: f.uid("a"), Fence: f.fence(5)}}
	got, err = f.writer.WriteDocumentGraph(ctx, del)
	if err != nil {
		t.Fatal(err)
	}
	if got.NodesDeleted != 1 || got.EdgesDeleted != 1 || got.FenceRejected != 0 {
		t.Fatalf("deletion = %#v, want one node and one DOCUMENTED_IN edge deleted", got)
	}
	if f.documents(t, f.uid("a")) != 0 {
		t.Fatal("deleted document A still exists")
	}
	if f.alertRules(t, f.uid("rule-a")) != 1 {
		t.Fatal("the deletion removed the AlertRule, which another writer owns")
	}
	if f.documents(t, f.uid("b")) != 1 || f.bridges(t, f.uid("b")) != 1 {
		t.Fatal("an unrelated document or its bridge was removed")
	}

	replay, err := f.writer.WriteDocumentGraph(ctx, del)
	if err != nil {
		t.Fatal(err)
	}
	if replay != (docgraph.WriteStats{}) {
		t.Fatalf("replay = %#v, want zero writes", replay)
	}
}

// TestLiveDocumentationSweepRemovesDroppedDocumentsBehindFence proves the
// complete-generation sweep (#12263): a sweep whose fence is older than the
// stored node leaves the scope untouched and is counted as fence-rejected;
// a not-older sweep removes only this writer's documents in the scope that
// the keep list omits, with their DOCUMENTED_IN edges. Kept documents, a
// document in another scope, and a same-scope document stamped by another
// writer all survive.
func TestLiveDocumentationSweepRemovesDroppedDocumentsBehindFence(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()
	f.seedDocuments(t, "a", "b", "c")

	// A document in another scope, and one in this scope that another writer
	// owns, must never be swept.
	other := f.write(f.otherScope)
	f.alertRule(t, "d")
	other.Documents = []docgraph.Document{f.doc("d", 5)}
	if _, err := f.writer.WriteDocumentGraph(ctx, other); err != nil {
		t.Fatal(err)
	}
	f.exec.exec(t, `MERGE (n:DocumentationDocument {uid: $uid}) SET n.scope_id = $scope, n.evidence_source = 'other/writer',
n.generation_id = 'gen-1', n.fencing_token = 1, n.observed_at_ns = 1`,
		map[string]any{"uid": f.uid("e"), "scope": f.scope})

	keep := []string{f.uid("b"), f.uid("c")}
	stale := f.write(f.scope)
	stale.Sweep = &docgraph.Sweep{Keep: keep, Fence: f.fence(4)}
	got, err := f.writer.WriteDocumentGraph(ctx, stale)
	if err != nil {
		t.Fatal(err)
	}
	if got.NodesDeleted != 0 || got.EdgesDeleted != 0 || got.FenceRejected != 1 {
		t.Fatalf("older sweep = %#v, want zero deletes and one fence rejection", got)
	}
	if f.documents(t, f.uid("a")) != 1 || f.bridges(t, f.uid("a")) != 1 {
		t.Fatal("an older sweep removed a newer document")
	}

	sweep := f.write(f.scope)
	sweep.Sweep = &docgraph.Sweep{Keep: keep, Fence: f.fence(5)}
	got, err = f.writer.WriteDocumentGraph(ctx, sweep)
	if err != nil {
		t.Fatal(err)
	}
	if got.NodesDeleted != 1 || got.EdgesDeleted != 1 || got.FenceRejected != 0 {
		t.Fatalf("sweep = %#v, want only document A and its DOCUMENTED_IN edge deleted", got)
	}
	if f.documents(t, f.uid("a")) != 0 {
		t.Fatal("document A, absent from the keep list, survived the sweep")
	}
	for _, name := range []string{"b", "c"} {
		if f.documents(t, f.uid(name)) != 1 || f.bridges(t, f.uid(name)) != 1 {
			t.Fatalf("kept document %s or its bridge was swept", name)
		}
	}
	if f.documents(t, f.uid("d")) != 1 || f.bridges(t, f.uid("d")) != 1 {
		t.Fatal("a document in another scope was swept")
	}
	if f.documents(t, f.uid("e")) != 1 {
		t.Fatal("a document owned by another writer was swept")
	}
	if f.alertRules(t, f.uid("rule-a")) != 1 {
		t.Fatal("the sweep removed the AlertRule, which another writer owns")
	}

	replay, err := f.writer.WriteDocumentGraph(ctx, sweep)
	if err != nil {
		t.Fatal(err)
	}
	if replay != (docgraph.WriteStats{}) {
		t.Fatalf("replay = %#v, want zero writes", replay)
	}
}

func collectPlanOperators(plan neo4jdriver.Plan, out *[]string) {
	if plan == nil {
		return
	}
	*out = append(*out, plan.Operator())
	for _, child := range plan.Children() {
		collectPlanOperators(child, out)
	}
}

// TestLiveDocumentationWorkItemSourceBridgeUsesFulltextIndexAndMatchesExactKeys
// proves WorkItemSourceMergeCypher (#12263) converges WorkItem-last writes
// through documentation_document_referenced_work_item_keys_ft with exact
// multi-key matching (ENG-1 never matches ENG-10), safely escapes Lucene
// metacharacters, and plans zero NodeByLabelScan or AllNodesScan operators.
func TestLiveDocumentationWorkItemSourceBridgeUsesFulltextIndexAndMatchesExactKeys(t *testing.T) {
	f := openLive(t)
	ctx := context.Background()

	keyEng1 := "ENG-1-" + f.suffix
	keyEng10 := "ENG-1-" + f.suffix + "0"
	keyOps99 := "OPS-99-" + f.suffix
	keySpecial := `A:B/C+D!E(F)*?"\` + "-" + f.suffix

	doc1 := f.doc("wi-doc-1", 5)
	doc1.ReferencedWorkItemKeys = []string{keyEng1, keyOps99, keySpecial}
	doc2 := f.doc("wi-doc-2", 5)
	doc2.ReferencedWorkItemKeys = []string{keyEng10}
	doc3 := f.doc("wi-doc-3", 5)
	doc3.ReferencedWorkItemKeys = []string{}

	w := f.write(f.scope)
	w.Documents = []docgraph.Document{doc1, doc2, doc3}
	if _, err := f.writer.WriteDocumentGraph(ctx, w); err != nil {
		t.Fatalf("WriteDocumentGraph: %v", err)
	}

	wiEng1 := f.uid("wi-eng1")
	wiEng10 := f.uid("wi-eng10")
	wiSpecial := f.uid("wi-special")
	for _, item := range []struct {
		uid string
		key string
	}{
		{wiEng1, keyEng1},
		{wiEng10, keyEng10},
		{wiSpecial, keySpecial},
	} {
		f.exec.exec(t, `MERGE (w:WorkItem {uid: $uid}) SET w.work_item_key = $key, w.scope_id = $scope`,
			map[string]any{"uid": item.uid, "key": item.key, "scope": f.scope})
	}

	for _, stmt := range WorkItemBridgeStatements([]string{wiEng1, wiEng10, wiSpecial}, 0) {
		if err := f.exec.Execute(ctx, stmt); err != nil {
			t.Fatalf("WorkItemBridgeStatements execute: %v", err)
		}
	}

	edgeCount := func(docUID, wiUID string) int64 {
		return f.exec.count(t,
			`MATCH (:DocumentationDocument {uid: $doc})-[e:REFERENCES_WORK_ITEM]->(:WorkItem {uid: $wi}) RETURN count(e) AS c`,
			map[string]any{"doc": docUID, "wi": wiUID},
		)
	}
	if edgeCount(doc1.UID, wiEng1) != 1 {
		t.Fatalf("expected REFERENCES_WORK_ITEM from doc1 to %s", keyEng1)
	}
	if edgeCount(doc2.UID, wiEng1) != 0 {
		t.Fatalf("prefix key %s falsely matched doc2 holding %s", keyEng1, keyEng10)
	}
	if edgeCount(doc2.UID, wiEng10) != 1 {
		t.Fatalf("expected REFERENCES_WORK_ITEM from doc2 to %s", keyEng10)
	}
	if edgeCount(doc1.UID, wiEng10) != 0 {
		t.Fatalf("key %s falsely matched doc1 holding %s", keyEng10, keyEng1)
	}
	if edgeCount(doc1.UID, wiSpecial) != 1 {
		t.Fatalf("expected REFERENCES_WORK_ITEM from doc1 to Lucene-metachar key %s", keySpecial)
	}

	session := f.exec.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: f.exec.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "EXPLAIN "+WorkItemSourceMergeCypher, map[string]any{
		"rows": []map[string]any{{"uid": wiEng1, "evidence_source": docgraph.EvidenceSourceWorkItem}},
	})
	if err != nil {
		t.Fatalf("EXPLAIN WorkItemSourceMergeCypher: %v", err)
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		t.Fatalf("EXPLAIN consume: %v", err)
	}
	plan := summary.Plan()
	var ops []string
	collectPlanOperators(plan, &ops)
	rendered, _ := plan.Arguments()["string-representation"].(string)
	if len(ops) == 0 || rendered == "" {
		t.Fatalf("WorkItemSourceMergeCypher EXPLAIN returned incomplete plan: ops=%v rendered=%q", ops, rendered)
	}
	combined := strings.Join(ops, ",") + "\n" + rendered
	if strings.Contains(combined, "NodeByLabelScan") || strings.Contains(combined, "AllNodesScan") {
		t.Fatalf("WorkItemSourceMergeCypher plan contains an unindexed scan:\n%s", rendered)
	}
	if !strings.Contains(combined, "ProcedureCall") || !strings.Contains(combined, "db.index.fulltext.queryNodes") {
		t.Fatalf("WorkItemSourceMergeCypher plan missing fulltext ProcedureCall:\n%s", rendered)
	}
}
