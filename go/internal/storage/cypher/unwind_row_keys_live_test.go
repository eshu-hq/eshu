// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

// Live backend-parity proof for the #6782 missing-row-key audit: every writer
// the audit fixed leaves an optional property null on BOTH graph backends when
// its input has no value, and a re-projection clears a junk token an older
// writer already stored.
//
// The pinned NornicDB v1.3.3 stores the literal expression text for a missing
// UNWIND row key ("row.call_kind"), where Neo4j reads null. This test drives
// the production EdgeWriter (code calls, evidence artifacts, submodule pins)
// and CodeInterprocEvidenceWriter against a live backend and reads each
// optional property back with `IS NOT NULL`, the predicate readers use.
//
// Run against a live graph container with ESHU_NEO4J_URI and
// ESHU_LIVE_GRAPH_BACKEND (nornicdb or neo4j) set:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:28000 go test ./internal/storage/cypher \
//	  -tags live_nornicdb_answer_truth -run TestLiveSparseWriterRowsLeaveOptionalPropertiesNull -count=1 -v
package cypher_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const liveSparsePrefix = "live-6782-sparse:"

func TestLiveSparseWriterRowsLeaveOptionalPropertiesNull(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	live := openLiveSourceToolGraph(ctx, t)

	cleanup := `MATCH (n) WHERE n.id STARTS WITH '` + liveSparsePrefix + `' OR n.uid STARTS WITH '` + liveSparsePrefix + `' DETACH DELETE n`
	live.write(ctx, t, cleanup, nil)
	defer live.write(context.Background(), t, cleanup, nil)
	for _, id := range []string{"repo-a", "repo-b", "repo-c"} {
		live.write(ctx, t, `CREATE (:Repository {id: $id, name: $id})`, map[string]any{"id": liveSparsePrefix + id})
	}
	for _, uid := range []string{"fn-1", "fn-2", "fn-3", "fn-src", "fn-sink"} {
		live.write(ctx, t, `CREATE (:Function {uid: $uid, id: $uid, name: $uid})`, map[string]any{"uid": liveSparsePrefix + uid})
	}

	// Recovery case: an edge an older writer already stamped with the junk
	// token. The fixed writer's re-projection must clear it.
	live.write(ctx, t, `MATCH (s:Function {uid: $s}) MATCH (t:Function {uid: $t})
		MERGE (s)-[rel:CALLS]->(t) SET rel.call_kind = 'row.call_kind'`,
		map[string]any{"s": liveSparsePrefix + "fn-1", "t": liveSparsePrefix + "fn-3"})

	edges := edgewriter.NewEdgeWriter(live, 0)
	write := func(domain string, payloads ...map[string]any) {
		t.Helper()
		rows := make([]sharedintent.Row, 0, len(payloads))
		for index, payload := range payloads {
			rows = append(rows, sharedintent.Row{
				IntentID:     domain + string(rune('a'+index)),
				RepositoryID: liveSparsePrefix + "repo-a",
				GenerationID: "gen-1",
				Payload:      payload,
			})
		}
		if _, err := edges.WriteEdges(ctx, domain, rows, "test/live-sparse"); err != nil {
			t.Fatalf("WriteEdges(%s): %v", domain, err)
		}
	}
	write(reducercontract.DomainCodeCalls,
		map[string]any{"caller_entity_id": liveSparsePrefix + "fn-1", "callee_entity_id": liveSparsePrefix + "fn-2"},
		map[string]any{
			"caller_entity_id": liveSparsePrefix + "fn-1", "callee_entity_id": liveSparsePrefix + "fn-3",
			"caller_entity_type": "Function", "callee_entity_type": "Function",
		},
	)
	write(reducercontract.DomainRepoDependency, map[string]any{
		"repo_id": liveSparsePrefix + "repo-a", "target_repo_id": liveSparsePrefix + "repo-b",
		"relationship_type": "DEPLOYS_FROM", "resolved_id": "resolved-1",
		"evidence_artifacts": []any{map[string]any{"evidence_kind": "HELM_VALUES_REFERENCE", "path": "values.yaml"}},
	})
	write(reducercontract.DomainSubmodulePinEdges, map[string]any{
		"parent_repo_id": liveSparsePrefix + "repo-a", "resolved_repo_id": liveSparsePrefix + "repo-c",
		"submodule_path": "vendor/c",
	})
	interproc := edgewriter.NewCodeInterprocEvidenceWriter(live, 0)
	if err := interproc.WriteCodeInterprocEvidence(ctx, []map[string]any{{
		"uid": liveSparsePrefix + "flow-1", "source_function_uid": liveSparsePrefix + "fn-src",
		"sink_function_uid": liveSparsePrefix + "fn-sink", "relative_path": "app/handler.go",
		"sink_kind": "sql", "source_kind": "http", "confidence": 0.9, "cloud": "",
	}}, "scope-1", "gen-1", "test/live-sparse"); err != nil {
		t.Fatalf("WriteCodeInterprocEvidence: %v", err)
	}

	checks := []struct {
		name     string
		cypher   string
		property string
	}{
		{
			"unlabelled CALLS call_kind",
			`MATCH (:Function {uid: $fn1})-[rel:CALLS]->(:Function {uid: $fn2}) RETURN rel.call_kind AS value`, "call_kind",
		},
		{
			"label-scoped CALLS call_kind (re-projected over a junk token)",
			`MATCH (:Function {uid: $fn1})-[rel:CALLS]->(:Function {uid: $fn3}) RETURN rel.call_kind AS value`, "call_kind",
		},
		{
			"EvidenceArtifact ref_value",
			`MATCH (:Repository {id: $ra})-[:HAS_DEPLOYMENT_EVIDENCE]->(a:EvidenceArtifact) RETURN a.ref_value AS value`, "ref_value",
		},
		{
			"EvidenceArtifact ref_pinned",
			`MATCH (:Repository {id: $ra})-[:HAS_DEPLOYMENT_EVIDENCE]->(a:EvidenceArtifact) RETURN a.ref_pinned AS value`, "ref_pinned",
		},
		{
			"EvidenceArtifact start_line",
			`MATCH (:Repository {id: $ra})-[:HAS_DEPLOYMENT_EVIDENCE]->(a:EvidenceArtifact) RETURN a.start_line AS value`, "start_line",
		},
		{
			"EvidenceArtifact commit_sha",
			`MATCH (:Repository {id: $ra})-[:HAS_DEPLOYMENT_EVIDENCE]->(a:EvidenceArtifact) RETURN a.commit_sha AS value`, "commit_sha",
		},
		{
			"PINS_SUBMODULE pinned_sha",
			`MATCH (:Repository {id: $ra})-[rel:PINS_SUBMODULE]->(:Repository {id: $rc}) RETURN rel.pinned_sha AS value`, "pinned_sha",
		},
		{
			"TAINT_FLOWS_TO why_trail_json",
			`MATCH (:Function {uid: $src})-[rel:TAINT_FLOWS_TO]->(:Function {uid: $sink}) RETURN rel.why_trail_json AS value`, "why_trail_json",
		},
		{
			"TAINT_FLOWS_TO why_trail_truncated",
			`MATCH (:Function {uid: $src})-[rel:TAINT_FLOWS_TO]->(:Function {uid: $sink}) RETURN rel.why_trail_truncated AS value`, "why_trail_truncated",
		},
	}
	readParams := map[string]any{
		"fn1": liveSparsePrefix + "fn-1", "fn2": liveSparsePrefix + "fn-2", "fn3": liveSparsePrefix + "fn-3",
		"src": liveSparsePrefix + "fn-src", "sink": liveSparsePrefix + "fn-sink",
		"ra": liveSparsePrefix + "repo-a", "rc": liveSparsePrefix + "repo-c",
	}
	for _, check := range checks {
		rows, err := live.Run(ctx, check.cypher, readParams)
		if err != nil {
			t.Fatalf("%s: read: %v", check.name, err)
		}
		if len(rows) != 1 {
			t.Fatalf("%s: got %d rows on %s, want 1 (the writer did not project the element)", check.name, len(rows), live.backend)
		}
		t.Logf("%s %s: %s = %#v", live.backend, check.name, check.property, rows[0]["value"])
		if rows[0]["value"] != nil {
			t.Errorf("%s: %s = %#v on %s, want null (the input had no value)",
				check.name, check.property, rows[0]["value"], live.backend)
		}
	}
}

// liveSourceToolGraph is a live Bolt session adapter that satisfies the
// writer's Executor/GroupExecutor/CountedWriteExecutor/CountedWriteGroupExecutor
// and schema bootstrap interfaces, and retries transient backend errors so a
// busy container does not flake the proof.
type liveSourceToolGraph struct {
	driver   neo4jdriver.DriverWithContext
	database string
	backend  string
}

var (
	_ graph.CypherExecutor                   = (*liveSourceToolGraph)(nil)
	_ graph.BackendVersionQuerier            = (*liveSourceToolGraph)(nil)
	_ sourcecypher.Executor                  = (*liveSourceToolGraph)(nil)
	_ sourcecypher.GroupExecutor             = (*liveSourceToolGraph)(nil)
	_ sourcecypher.CountedWriteExecutor      = (*liveSourceToolGraph)(nil)
	_ sourcecypher.CountedWriteGroupExecutor = (*liveSourceToolGraph)(nil)
)

func openLiveSourceToolGraph(ctx context.Context, t *testing.T) *liveSourceToolGraph {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required")
	}
	backend := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND"))
	if backend == "" {
		backend = string(graph.SchemaBackendNornicDB)
	}
	if backend != string(graph.SchemaBackendNornicDB) && backend != string(graph.SchemaBackendNeo4j) {
		t.Fatalf("ESHU_LIVE_GRAPH_BACKEND = %q, want nornicdb or neo4j", backend)
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "nornic"
		if backend == string(graph.SchemaBackendNeo4j) {
			database = "neo4j"
		}
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify connectivity: %v", err)
	}
	live := &liveSourceToolGraph{driver: driver, database: database, backend: backend}
	if err := graph.EnsureSchemaWithBackend(ctx, live, slog.New(slog.DiscardHandler), graph.SchemaBackend(backend)); err != nil {
		t.Fatalf("ensure %s schema: %v", backend, err)
	}
	return live
}

// ExecuteCypher satisfies graph.CypherExecutor for schema bootstrap.
func (g *liveSourceToolGraph) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return g.withRetry(ctx, func() error { return g.runWrite(ctx, []string{stmt.Cypher}, []map[string]any{stmt.Parameters}) })
}

// QueryBackendVersion implements graph.BackendVersionQuerier against the live
// backend, so this proof passes the #11535 version gate before the production
// NornicDB schema applies (the Neo4j leg never consults it).
func (g *liveSourceToolGraph) QueryBackendVersion(ctx context.Context) (string, error) {
	rows, err := g.Run(ctx, graph.NornicDBBackendVersionCypher, nil)
	if err != nil {
		return "", fmt.Errorf("query nornicdb backend version: %w", err)
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("nornicdb backend version: dbms.components() returned no rows")
	}
	return graph.NornicDBComponentVersionFromCell(rows[0]["versions"])
}

// Execute satisfies sourcecypher.Executor with one auto-retried transaction.
func (g *liveSourceToolGraph) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return g.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

// ExecuteGroup satisfies sourcecypher.GroupExecutor: one managed write
// transaction, the same shape the reducer's grouped executor uses.
func (g *liveSourceToolGraph) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	cyphers := make([]string, 0, len(stmts))
	params := make([]map[string]any, 0, len(stmts))
	for _, stmt := range stmts {
		cyphers = append(cyphers, stmt.Cypher)
		params = append(params, stmt.Parameters)
	}
	return g.withRetry(ctx, func() error { return g.runWrite(ctx, cyphers, params) })
}

// ExecuteCountedWrite satisfies sourcecypher.CountedWriteExecutor for live
// backend tests (#10938): run the mutating statement and report its
// MatchedCountColumn value, failing closed unless exactly one row reports
// the column — the same strictness as the production runner.
func (g *liveSourceToolGraph) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	counts, err := g.ExecuteCountedWriteGroup(ctx, []sourcecypher.Statement{stmt})
	if err != nil {
		return 0, err
	}
	return counts[0], nil
}

// ExecuteCountedWriteGroup satisfies sourcecypher.CountedWriteGroupExecutor
// for live backend tests (#10938): one managed write transaction reporting
// one matched count per statement, aligned with stmts.
func (g *liveSourceToolGraph) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	if len(stmts) == 0 {
		return nil, nil
	}
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: g.database})
	defer func() { _ = session.Close(ctx) }()

	rawCounts, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		counts := make([]int64, 0, len(stmts))
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			count, collectErr := collectLiveMatchedCount(ctx, result)
			if collectErr != nil {
				return nil, collectErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
			counts = append(counts, count)
		}
		return counts, nil
	})
	if err != nil {
		return nil, err
	}
	counts, ok := rawCounts.([]int64)
	if !ok {
		return nil, fmt.Errorf("counted write group returned an unexpected count shape")
	}
	return counts, sourcecypher.CountedWriteCounts(stmts, counts)
}

// collectLiveMatchedCount drains one counted write statement's RETURN rows
// and returns its MatchedCountColumn value (#10938). A `RETURN count(...)`
// template yields exactly one row on both supported backends; zero rows or
// more than one fails the batch closed.
func collectLiveMatchedCount(ctx context.Context, result neo4jdriver.ResultWithContext) (int64, error) {
	var count int64
	rows := 0
	for result.Next(ctx) {
		record := result.Record()
		if record == nil {
			continue
		}
		value, found := record.Get(sourcecypher.MatchedCountColumn)
		if !found {
			return 0, fmt.Errorf("counted write statement did not return %q", sourcecypher.MatchedCountColumn)
		}
		n, ok := sourcecypher.CountProbeIntValue(value)
		if !ok {
			return 0, fmt.Errorf("counted write statement returned a non-integer %q value", sourcecypher.MatchedCountColumn)
		}
		count = n
		rows++
	}
	if err := result.Err(); err != nil {
		return 0, err
	}
	if rows != 1 {
		return 0, fmt.Errorf("counted write statement returned %d rows, want exactly 1", rows)
	}
	return count, nil
}

func (g *liveSourceToolGraph) runWrite(ctx context.Context, cyphers []string, params []map[string]any) error {
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: g.database})
	defer func() { _ = session.Close(ctx) }()
	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		for i, cypher := range cyphers {
			result, err := tx.Run(ctx, cypher, params[i])
			if err != nil {
				return nil, err
			}
			if _, err := result.Consume(ctx); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return err
}

// Run executes a read Cypher query against the live backend.
func (g *liveSourceToolGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	var rows []map[string]any
	err := g.withRetry(ctx, func() error {
		session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: g.database})
		defer func() { _ = session.Close(ctx) }()
		result, err := session.Run(ctx, cypher, params)
		if err != nil {
			return err
		}
		records, err := result.Collect(ctx)
		if err != nil {
			return err
		}
		rows = make([]map[string]any, 0, len(records))
		for _, record := range records {
			rows = append(rows, record.AsMap())
		}
		return nil
	})
	return rows, err
}

func (g *liveSourceToolGraph) write(ctx context.Context, t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	if err := g.withRetry(ctx, func() error { return g.runWrite(ctx, []string{cypher}, []map[string]any{params}) }); err != nil {
		t.Fatalf("write %q: %v", cypher, err)
	}
}

// withRetry retries transient backend errors a bounded number of times.
func (g *liveSourceToolGraph) withRetry(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = fn(); err == nil || !neo4jdriver.IsRetryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
	return fmt.Errorf("after 5 attempts: %w", err)
}
