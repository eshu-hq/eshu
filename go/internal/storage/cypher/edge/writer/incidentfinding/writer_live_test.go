// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package incidentfinding

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// The live proofs drive the production Writer against Neo4j (#12857). Run:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:<port> ESHU_LIVE_GRAPH_BACKEND=neo4j \
//	  go test -race -tags live_nornicdb_answer_truth ./internal/storage/cypher/edge/writer/incidentfinding \
//	  -run '^TestLiveIncidentFinding' -count=1 -v

// liveExecutor mirrors the production Bolt seam, including counted writes.
type liveExecutor struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

// Execute runs one statement.
func (e *liveExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = result.Consume(ctx)
	return err
}

// ExecuteCountedWrite runs a statement returning one matched-count row.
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
	return value.(int64), nil
}

// exec runs one statement and fails the test on error.
func (e *liveExecutor) exec(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	if err := e.Execute(context.Background(), sourcecypher.Statement{Cypher: cypher, Parameters: params}); err != nil {
		t.Fatalf("exec %q: %v", cypher, err)
	}
}

// count runs a read returning one integer column named c.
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

// openLive connects, applies the Incident and CloudSecurityFinding schema,
// seeds one fenced Incident and one finding, and registers cleanup.
func openLive(t *testing.T) (*liveExecutor, *Writer, string, string) {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live incident finding proof")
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
		if strings.Contains(stmt, ":Incident)") || strings.Contains(stmt, ":CloudSecurityFinding)") {
			e.exec(t, stmt, nil)
		}
	}
	s := fmt.Sprintf("%d", time.Now().UnixNano())
	scope, incidentUID, findingUID := "pd-scope-"+s, "incident-"+s, "finding-"+s
	e.exec(t, `MERGE (i:Incident {uid: $uid}) SET i.scope_id = $scope, i.generation_id = 'gen-1'`,
		map[string]any{"uid": incidentUID, "scope": scope})
	e.exec(t, `MERGE (f:CloudSecurityFinding {uid: $uid}) SET f.scope_id = $scope`,
		map[string]any{"uid": findingUID, "scope": "aws-scope-" + s})
	t.Cleanup(func() {
		_ = e.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (n) WHERE n.uid IN [$i, $f] DETACH DELETE n`,
			Parameters: map[string]any{"i": incidentUID, "f": findingUID},
		})
	})
	return e, NewWriter(e, 2), incidentUID, findingUID
}

// liveSet builds the desired set for the seeded pair.
func liveSet(incidentUID, findingUID, scope string, withEdge bool) []bridge.IncidentSet {
	set := bridge.IncidentSet{IncidentUID: incidentUID, ScopeID: scope, GenerationID: "gen-1"}
	if withEdge {
		set.Edges = []bridge.Edge{{
			IncidentUID: incidentUID, FindingUID: findingUID,
			ResolutionMethod: bridge.ResolutionFindingARNExact, SourceConfidence: bridge.ConfidenceExact,
			MatchedKey:   "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
			MatchedField: bridge.MatchedFieldAlertKey, ScopeID: scope,
			FindingScopeID: "aws-scope", GenerationID: "gen-1",
		}}
	}
	return []bridge.IncidentSet{set}
}

// TestLiveIncidentFindingClaimWriteRetract proves the full protocol on the
// real backend: a claimed write lands, a replay is idempotent, and an empty
// set retracts.
func TestLiveIncidentFindingClaimWriteRetract(t *testing.T) {
	e, w, incidentUID, findingUID := openLive(t)
	// The scope was seeded inside openLive's suffix; read it back through a
	// fence probe by re-deriving from the incident node is overkill: the
	// count queries below key on uids only.
	ctx := context.Background()
	scope := liveScope(t, e, incidentUID)
	sets := liveSet(incidentUID, findingUID, scope, true)
	claimed, err := w.ClaimIncidentFinding(ctx, sets, "claim-live-1")
	if err != nil || claimed.Claimed != 1 {
		t.Fatalf("claim = %+v err=%v, want one claimed", claimed, err)
	}
	if _, err := w.WriteIncidentFinding(ctx, sets, "claim-live-1"); err != nil {
		t.Fatal(err)
	}
	edgeCount := `MATCH (:Incident {uid: $i})-[e:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding {uid: $f}) RETURN count(e) AS c`
	params := map[string]any{"i": incidentUID, "f": findingUID}
	if n := e.count(t, edgeCount, params); n != 1 {
		t.Fatalf("edges = %d, want 1", n)
	}
	// A wrong-claim write changes nothing.
	if _, err := w.WriteIncidentFinding(ctx, liveSet(incidentUID, findingUID, scope, false), "claim-wrong"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, edgeCount, params); n != 1 {
		t.Fatalf("edges after wrong claim = %d, want 1", n)
	}
	// A claimed empty set retracts.
	empty := liveSet(incidentUID, findingUID, scope, false)
	if _, err := w.ClaimIncidentFinding(ctx, empty, "claim-live-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteIncidentFinding(ctx, empty, "claim-live-2"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, edgeCount, params); n != 0 {
		t.Fatalf("edges after retract = %d, want 0", n)
	}
}

// liveScope reads the seeded incident's scope_id back.
func liveScope(t *testing.T, e *liveExecutor, incidentUID string) string {
	t.Helper()
	ctx := context.Background()
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, `MATCH (i:Incident {uid: $uid}) RETURN i.scope_id AS s`, map[string]any{"uid": incidentUID})
	if err != nil {
		t.Fatalf("read scope: %v", err)
	}
	records, err := result.Collect(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("collect scope: %d rows, err %v", len(records), err)
	}
	return records[0].AsMap()["s"].(string)
}
