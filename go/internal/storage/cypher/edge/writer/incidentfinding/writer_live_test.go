// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package incidentfinding

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// The live proofs drive the production Index, Projector, and Writer against
// Neo4j (#12857). Run:
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:<port> ESHU_LIVE_GRAPH_BACKEND=neo4j \
//	  go test -race -tags live_nornicdb_answer_truth ./internal/storage/cypher/edge/writer/incidentfinding \
//	  -run '^TestLiveIncidentFinding' -count=1 -v

// liveExecutor mirrors the production Bolt seam, including counted writes and
// read queries for Index.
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

// Run executes a read-only Cypher query for Index.
func (e *liveExecutor) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.AsMap())
	}
	return out, nil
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
	rows, err := e.Run(context.Background(), cypher, params)
	if err != nil || len(rows) != 1 {
		t.Fatalf("count %q: %d rows, err %v", cypher, len(rows), err)
	}
	return rows[0]["c"].(int64)
}

type liveMemoryKeyStore struct {
	mu      sync.Mutex
	byScope map[string][]bridge.KeyRow
}

func (k *liveMemoryKeyStore) ReplaceIncidentKeys(_ context.Context, scopeID, _ string, rows []bridge.KeyRow) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.byScope == nil {
		k.byScope = map[string][]bridge.KeyRow{}
	}
	k.byScope[scopeID] = append([]bridge.KeyRow(nil), rows...)
	return nil
}

func (k *liveMemoryKeyStore) IncidentsForFindingKeys(_ context.Context, keys []string) ([]bridge.IncidentEvidence, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	want := map[string]struct{}{}
	for _, key := range keys {
		want[key] = struct{}{}
	}
	seen := map[string]struct{}{}
	var out []bridge.IncidentEvidence
	for _, rows := range k.byScope {
		for _, row := range rows {
			if _, ok := want[row.FindingKey]; !ok {
				continue
			}
			if _, dup := seen[row.Incident.IncidentUID]; dup {
				continue
			}
			seen[row.Incident.IncidentUID] = struct{}{}
			out = append(out, row.Incident)
		}
	}
	return out, nil
}

// openLiveDriver connects with ESHU_NEO4J_USER/ESHU_NEO4J_PASSWORD when set,
// falling back to NoAuth, and ensures Incident/CloudSecurityFinding DDL.
func openLiveDriver(t *testing.T) (*liveExecutor, *Writer, string) {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required for the live incident finding proof")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	auth := neo4jdriver.NoAuth()
	user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USER"))
	pass := os.Getenv("ESHU_NEO4J_PASSWORD")
	if user != "" || pass != "" {
		auth = neo4jdriver.BasicAuth(user, pass, "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, auth)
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
	return e, NewIncidentFindingGraphWriter(e, 2), fmt.Sprintf("%d", time.Now().UnixNano())
}

// liveSet builds the desired set for the seeded pair.
func liveSet(incidentUID, findingUID, scope, gen string, withEdge bool) []bridge.IncidentSet {
	set := bridge.IncidentSet{IncidentUID: incidentUID, ScopeID: scope, GenerationID: gen}
	if withEdge {
		set.Edges = []bridge.Edge{{
			IncidentUID: incidentUID, FindingUID: findingUID,
			ResolutionMethod: bridge.ResolutionFindingARNExact, SourceConfidence: bridge.ConfidenceExact,
			MatchedKey:   "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
			MatchedField: bridge.MatchedFieldAlertKey, ScopeID: scope,
			FindingScopeID: "aws-scope", GenerationID: gen,
		}}
	}
	return []bridge.IncidentSet{set}
}

// TestLiveIncidentFindingClaimWriteRetract proves the full protocol on the
// real backend: claimed write lands, wrong claim and stale-generation fence
// reject cleanly, and a claimed empty set retracts.
func TestLiveIncidentFindingClaimWriteRetract(t *testing.T) {
	e, w, s := openLiveDriver(t)
	ctx := context.Background()
	scope, incidentUID, findingUID := "pd-scope-"+s, "incident-"+s, "finding-"+s
	e.exec(t, `MERGE (i:Incident {uid: $uid}) SET i.scope_id = $scope, i.generation_id = 'gen-2'`,
		map[string]any{"uid": incidentUID, "scope": scope})
	e.exec(t, `MERGE (f:CloudSecurityFinding {uid: $uid}) SET f.scope_id = $scope`,
		map[string]any{"uid": findingUID, "scope": "aws-scope-" + s})
	t.Cleanup(func() {
		_ = e.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (n) WHERE n.uid IN [$i, $f] DETACH DELETE n`,
			Parameters: map[string]any{"i": incidentUID, "f": findingUID},
		})
	})

	// Stale generation fence must claim 0 and write 0 edges.
	stale := liveSet(incidentUID, findingUID, scope, "gen-1", true)
	claimed, err := w.ClaimIncidentFinding(ctx, stale, "claim-stale")
	if err != nil || claimed.Claimed != 0 {
		t.Fatalf("stale claim = %+v err=%v, want 0 claimed", claimed, err)
	}
	if _, err := w.WriteIncidentFinding(ctx, stale, "claim-stale"); err != nil {
		t.Fatal(err)
	}
	edgeCount := `MATCH (:Incident {uid: $i})-[e:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding {uid: $f}) RETURN count(e) AS c`
	params := map[string]any{"i": incidentUID, "f": findingUID}
	if n := e.count(t, edgeCount, params); n != 0 {
		t.Fatalf("edges after stale fence = %d, want 0", n)
	}

	// Active generation claims and writes the edge + properties.
	sets := liveSet(incidentUID, findingUID, scope, "gen-2", true)
	claimed, err = w.ClaimIncidentFinding(ctx, sets, "claim-live-1")
	if err != nil || claimed.Claimed != 1 {
		t.Fatalf("claim = %+v err=%v, want 1 claimed", claimed, err)
	}
	if _, err := w.WriteIncidentFinding(ctx, sets, "claim-live-1"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, edgeCount, params); n != 1 {
		t.Fatalf("edges = %d, want 1", n)
	}
	// Wrong-claim write changes nothing.
	if _, err := w.WriteIncidentFinding(ctx, liveSet(incidentUID, findingUID, scope, "gen-2", false), "claim-wrong"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, edgeCount, params); n != 1 {
		t.Fatalf("edges after wrong claim = %d, want 1", n)
	}
	// Claimed empty set retracts.
	empty := liveSet(incidentUID, findingUID, scope, "gen-2", false)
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

// TestLiveIncidentFindingTruthMatrix exercises Index + Match + Projector +
// Writer against real Neo4j across exact ARN, exact finding ID, derived single
// candidate, derived ambiguous 2-candidate -> 0 edges, and both arrival orders.
func TestLiveIncidentFindingTruthMatrix(t *testing.T) {
	e, w, s := openLiveDriver(t)
	ctx := context.Background()
	keys := &liveMemoryKeyStore{}
	proj := &bridge.Projector{Keys: keys, Findings: Index{Runner: e}, Writer: w}
	var cleanupUIDs []string
	t.Cleanup(func() {
		if len(cleanupUIDs) > 0 {
			_ = e.Execute(context.Background(), sourcecypher.Statement{
				Cypher:     `MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`,
				Parameters: map[string]any{"uids": cleanupUIDs},
			})
		}
	})
	seedIncident := func(uid, scope, gen string) {
		cleanupUIDs = append(cleanupUIDs, uid)
		e.exec(t, `MERGE (i:Incident {uid: $uid}) SET i.scope_id = $scope, i.generation_id = $gen`,
			map[string]any{"uid": uid, "scope": scope, "gen": gen})
	}
	seedFinding := func(uid, scope, fid, arn, account, ftype, seen string) {
		cleanupUIDs = append(cleanupUIDs, uid)
		e.exec(t, `MERGE (f:CloudSecurityFinding {uid: $uid})
			SET f.scope_id = $scope, f.finding_id = $fid, f.finding_arn = $arn,
			    f.account_id = $account, f.finding_type = $ftype,
			    f.first_seen_at = $seen, f.last_seen_at = $seen, f.is_sample = false`,
			map[string]any{
				"uid": uid, "scope": scope, "fid": fid, "arn": arn,
				"account": account, "ftype": ftype, "seen": seen,
			})
	}
	countIncidentEdges := func(incidentUID string) int64 {
		return e.count(t, `MATCH (:Incident {uid: $i})-[e:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding) RETURN count(e) AS c`,
			map[string]any{"i": incidentUID})
	}

	now := time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC)
	scope := "pd-matrix-" + s
	awsScope := "aws-matrix-" + s

	// 1. Exact ARN match (finding-first arrival).
	arn1 := "arn:aws:guardduty:us-east-1:111122223333:detector/d1/finding/" + s + "arn"
	seedFinding("f-arn-"+s, awsScope, "fid-arn-"+s, arn1, "111122223333", "Backdoor:EC2/C&CActivity.B", now.Format(time.RFC3339))
	seedIncident("i-arn-"+s, scope, "gen-1")
	if err := proj.ReconcileIncidents(ctx, scope, "gen-1", []bridge.IncidentEvidence{{
		IncidentUID: "i-arn-" + s, ScopeID: scope, GenerationID: "gen-1", AlertKey: arn1, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("exact ARN reconcile: %v", err)
	}
	if n := countIncidentEdges("i-arn-" + s); n != 1 {
		t.Fatalf("exact ARN edges = %d, want 1", n)
	}

	// 2. Exact finding ID match (incident-first arrival -> finding arrives later).
	fid2 := "abcdef0123456789abcdef0123456789"
	seedIncident("i-id-"+s, scope, "gen-2")
	if err := proj.ReconcileIncidents(ctx, scope, "gen-2", []bridge.IncidentEvidence{{
		IncidentUID: "i-id-" + s, ScopeID: scope, GenerationID: "gen-2",
		Title: "GuardDuty alert " + fid2, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("incident-first reconcile: %v", err)
	}
	if n := countIncidentEdges("i-id-" + s); n != 0 {
		t.Fatalf("incident-first before finding edges = %d, want 0", n)
	}
	seedFinding("f-id-"+s, awsScope, fid2, "", "111122223333", "Backdoor:EC2/C&CActivity.B", now.Format(time.RFC3339))
	if err := proj.ReconcileFindings(ctx, []bridge.FindingCandidate{{
		FindingUID: "f-id-" + s, FindingID: fid2, AccountID: "111122223333", FindingType: "Backdoor:EC2/C&CActivity.B",
		ScopeID: awsScope, FirstSeenAt: now, LastSeenAt: now,
	}}); err != nil {
		t.Fatalf("finding-second reconcile: %v", err)
	}
	if n := countIncidentEdges("i-id-" + s); n != 1 {
		t.Fatalf("exact ID after finding arrival edges = %d, want 1", n)
	}

	// 3. Derived 1-candidate match -> 1 edge.
	acctDerived := "222233334444"
	ftypeDerived := "UnauthorizedAccess:IAMUser/MaliciousIPCaller"
	seedFinding("f-drv1-"+s, awsScope, "fid-drv1-"+s, "", acctDerived, ftypeDerived, now.Add(-5*time.Minute).Format(time.RFC3339))
	seedIncident("i-drv1-"+s, scope, "gen-3")
	if err := proj.ReconcileIncidents(ctx, scope, "gen-3", []bridge.IncidentEvidence{{
		IncidentUID: "i-drv1-" + s, ScopeID: scope, GenerationID: "gen-3",
		Summary: "account " + acctDerived + " " + ftypeDerived, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("derived single reconcile: %v", err)
	}
	if n := countIncidentEdges("i-drv1-" + s); n != 1 {
		t.Fatalf("derived single edges = %d, want 1", n)
	}

	// 4. Derived ambiguous 2-candidate -> 0 edges.
	acctAmb := "333344445555"
	seedFinding("f-amb1-"+s, awsScope, "fid-amb1-"+s, "", acctAmb, ftypeDerived, now.Add(-3*time.Minute).Format(time.RFC3339))
	seedFinding("f-amb2-"+s, awsScope, "fid-amb2-"+s, "", acctAmb, ftypeDerived, now.Add(-2*time.Minute).Format(time.RFC3339))
	seedIncident("i-amb-"+s, scope, "gen-4")
	if err := proj.ReconcileIncidents(ctx, scope, "gen-4", []bridge.IncidentEvidence{{
		IncidentUID: "i-amb-" + s, ScopeID: scope, GenerationID: "gen-4",
		Summary: "account " + acctAmb + " " + ftypeDerived, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("derived ambiguous reconcile: %v", err)
	}
	if n := countIncidentEdges("i-amb-" + s); n != 0 {
		t.Fatalf("derived ambiguous edges = %d, want 0", n)
	}
}
