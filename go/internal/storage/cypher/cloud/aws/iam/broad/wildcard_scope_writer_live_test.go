// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package broad

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type broadBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openBroadBoltRunner(t *testing.T) *broadBoltRunner {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	}
	if database == "" {
		database = strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE"))
	}
	if database == "" {
		database = "neo4j"
	}

	driver, err := neo4jdriver.NewDriverWithContext(dsn, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	runner := &broadBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *broadBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *broadBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	for _, stmt := range stmts {
		if _, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
			res, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if err != nil {
				return nil, err
			}
			_, err = res.Consume(ctx)
			return nil, err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *broadBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *broadBoltRunner) runCypher(ctx context.Context, cypher string, params map[string]any) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: params})
}

func (r *broadBoltRunner) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rec.AsMap())
	}
	return rows, nil
}

// TestWildcardScopeWriterLiveRetractParity proves WildcardScopeWriter's
// batched :IAMWildcardScope + CAN_PERFORM_BROAD upsert and sequential
// DETACH DELETE retraction against a real Neo4j backend: missing principals
// never leave orphan :IAMWildcardScope nodes, retracting scopeA removes only
// scopeA's :IAMWildcardScope nodes and CAN_PERFORM_BROAD edges while keeping
// :CloudResource principals and sibling scopeB intact.
func TestWildcardScopeWriterLiveRetractParity(t *testing.T) {
	ctx := context.Background()
	runner := openBroadBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	scopeA := "aws:12305001:global:iam:" + suffix
	scopeB := "aws:12305999:global:iam:" + suffix
	principalA := "aws:12305001:global:aws_iam_role:role-a-" + suffix
	principalB := "aws:12305999:global:aws_iam_role:role-b-" + suffix
	missingPrincipal := "aws:12305001:global:aws_iam_role:role-missing-" + suffix
	scopeNodeAStale := "broad-a-stale-" + suffix
	scopeNodeAKept := "broad-a-kept-" + suffix
	scopeNodeANew := "broad-a-new-" + suffix
	scopeNodeB := "broad-b-" + suffix
	orphanNode := "broad-orphan-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (n:IAMWildcardScope) WHERE n.uid IN $uids DETACH DELETE n`,
			map[string]any{"uids": []string{scopeNodeAStale, scopeNodeAKept, scopeNodeANew, scopeNodeB, orphanNode}})
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{principalA, principalB, missingPrincipal}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{principalA, principalB}},
	); err != nil {
		t.Fatalf("seed principal CloudResource nodes: %v", err)
	}

	writer := NewWildcardScopeWriter(runner, 2)
	row := func(uid, account, principal string) map[string]any {
		return map[string]any{
			"uid":              uid,
			"id":               uid,
			"account_id":       account,
			"scope_kind":       "service_wildcard",
			"service":          "s3",
			"resource_pattern": "*",
			"principal_uid":    principal,
			"actions":          []string{"s3:*"},
			"action_count":     int64(1),
			"wildcard_tier":    "service_full",
			"conditioned":      false,
			"condition_keys":   []string{},
			"grant_sources":    []string{"inline"},
			"evaluation_scope": "identity_policy_broad_grant",
			"confidence_tier":  "broad_grant",
			"resolution_mode":  "wildcard_pattern",
			"source_fact_ids":  []string{"fact-" + uid},
		}
	}

	// Gen N-1: write stale + kept items for scopeA (plus orphan check), and sibling scopeB.
	if err := writer.WriteIAMBroadGrants(ctx, []map[string]any{
		row(scopeNodeAStale, "12305001", principalA),
		row(scopeNodeAKept, "12305001", principalA),
		row(orphanNode, "12305001", missingPrincipal),
	}, scopeA, "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(scopeA gen-1) error = %v", err)
	}
	if err := writer.WriteIAMBroadGrants(ctx, []map[string]any{
		row(scopeNodeB, "12305999", principalB),
	}, scopeB, "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(scopeB gen-1) error = %v", err)
	}

	orphanCheck, err := runner.Query(ctx, `MATCH (n:IAMWildcardScope {uid: $uid}) RETURN count(n) AS cnt`, map[string]any{"uid": orphanNode})
	if err != nil {
		t.Fatalf("query orphan IAMWildcardScope: %v", err)
	}
	if len(orphanCheck) != 1 || orphanCheck[0]["cnt"].(int64) != 0 {
		t.Fatalf("missing principal left orphan IAMWildcardScope node: %+v", orphanCheck)
	}

	// Gen N (write-then-retract): write kept + new items under gen-2, then retract stale (<> gen-2).
	if err := writer.WriteIAMBroadGrants(ctx, []map[string]any{
		row(scopeNodeAKept, "12305001", principalA),
		row(scopeNodeANew, "12305001", principalA),
	}, scopeA, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(scopeA gen-2) error = %v", err)
	}
	if err := writer.RetractIAMBroadGrants(ctx, []string{scopeA}, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractIAMBroadGrants(scopeA gen-2) error = %v", err)
	}

	staleRows, err := runner.Query(ctx, `
MATCH (n:IAMWildcardScope {uid: $uid}) RETURN count(n) AS cnt`, map[string]any{"uid": scopeNodeAStale})
	if err != nil {
		t.Fatalf("query stale gen-1 IAMWildcardScope: %v", err)
	}
	if len(staleRows) != 1 || staleRows[0]["cnt"].(int64) != 0 {
		t.Fatalf("gen-1 stale IAMWildcardScope count after gen-2 retract = %+v, want 0", staleRows)
	}
	for _, uid := range []string{scopeNodeAKept, scopeNodeANew} {
		surviving, err := runner.Query(ctx, `
MATCH (p:CloudResource {uid: $p})-[rel:CAN_PERFORM_BROAD]->(n:IAMWildcardScope {uid: $uid})
RETURN count(rel) AS edges, n.generation_id AS node_gen, rel.generation_id AS rel_gen`,
			map[string]any{"p": principalA, "uid": uid})
		if err != nil {
			t.Fatalf("query surviving gen-2 IAMWildcardScope %s: %v", uid, err)
		}
		if len(surviving) != 1 || surviving[0]["edges"].(int64) != 1 || surviving[0]["node_gen"] != "gen-2" || surviving[0]["rel_gen"] != "gen-2" {
			t.Fatalf("gen-2 IAMWildcardScope %s did not survive retract intact: %+v", uid, surviving)
		}
	}

	// Gen N+1 empty generation: retract with gen-3 sweeps all gen-2 rows cleanly.
	if err := writer.RetractIAMBroadGrants(ctx, []string{scopeA}, "gen-3", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractIAMBroadGrants(scopeA gen-3) error = %v", err)
	}

	retracted, err := runner.Query(ctx, `
MATCH (n:IAMWildcardScope) WHERE n.scope_id = $scope AND n.evidence_source = $src
RETURN count(n) AS cnt`, map[string]any{"scope": scopeA, "src": IAMBroadGrantEvidenceSource})
	if err != nil {
		t.Fatalf("query retracted scopeA IAMWildcardScope: %v", err)
	}
	if len(retracted) != 1 || retracted[0]["cnt"].(int64) != 0 {
		t.Fatalf("scopeA IAMWildcardScope count after empty-gen retract = %+v, want 0", retracted)
	}

	principalCheck, err := runner.Query(ctx, `MATCH (p:CloudResource {uid: $uid}) RETURN count(p) AS cnt`, map[string]any{"uid": principalA})
	if err != nil {
		t.Fatalf("query surviving principalA: %v", err)
	}
	if len(principalCheck) != 1 || principalCheck[0]["cnt"].(int64) != 1 {
		t.Fatalf("principalA CloudResource node should survive DETACH DELETE of IAMWildcardScope, got %+v", principalCheck)
	}

	keptCheck, err := runner.Query(ctx, `
MATCH (p:CloudResource {uid: $p})-[rel:CAN_PERFORM_BROAD]->(s:IAMWildcardScope {uid: $s})
RETURN count(rel) AS edges, s.scope_id AS scope_id`,
		map[string]any{"p": principalB, "s": scopeNodeB})
	if err != nil {
		t.Fatalf("query surviving scopeB broad grant: %v", err)
	}
	if len(keptCheck) != 1 || keptCheck[0]["edges"].(int64) != 1 || keptCheck[0]["scope_id"] != scopeB {
		t.Fatalf("sibling scopeB broad grant did not survive retract intact: %+v", keptCheck)
	}
}

// TestWildcardScopeWriterLiveSharedNodePartialRevocation proves that when two
// principals in one scope share the same :IAMWildcardScope node UID in gen-1
// and only principal B's broad grant is revoked in gen-2, RetractIAMBroadGrants
// deletes principal B's stale gen-1 CAN_PERFORM_BROAD edge while preserving
// principal A's gen-2 edge and the shared :IAMWildcardScope node.
func TestWildcardScopeWriterLiveSharedNodePartialRevocation(t *testing.T) {
	ctx := context.Background()
	runner := openBroadBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	scopeID := "aws:12305002:global:iam:" + suffix
	principalA := "aws:12305002:global:aws_iam_role:shared-role-a-" + suffix
	principalB := "aws:12305002:global:aws_iam_role:shared-role-b-" + suffix
	sharedScopeUID := "broad-shared-s3-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (n:IAMWildcardScope) WHERE n.uid = $uid DETACH DELETE n`,
			map[string]any{"uid": sharedScopeUID})
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{principalA, principalB}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{principalA, principalB}},
	); err != nil {
		t.Fatalf("seed principal CloudResource nodes: %v", err)
	}

	writer := NewWildcardScopeWriter(runner, 10)
	makeRow := func(principal, factID string) map[string]any {
		return map[string]any{
			"uid":              sharedScopeUID,
			"id":               sharedScopeUID,
			"account_id":       "12305002",
			"scope_kind":       "service_wildcard",
			"service":          "s3",
			"resource_pattern": "*",
			"principal_uid":    principal,
			"actions":          []string{"s3:*"},
			"action_count":     int64(1),
			"wildcard_tier":    "service_full",
			"conditioned":      false,
			"condition_keys":   []string{},
			"grant_sources":    []string{"inline"},
			"evaluation_scope": "identity_policy",
			"confidence_tier":  "broad_grant",
			"resolution_mode":  "wildcard_pattern",
			"source_fact_ids":  []string{factID},
		}
	}

	// Gen-1: both principalA and principalB attach CAN_PERFORM_BROAD to the SAME IAMWildcardScope node.
	if err := writer.WriteIAMBroadGrants(ctx, []map[string]any{
		makeRow(principalA, "fact-a-1"),
		makeRow(principalB, "fact-b-1"),
	}, scopeID, "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(gen-1) error = %v", err)
	}

	// Gen-2: principalB's grant is revoked while principalA keeps its grant on the shared node.
	if err := writer.WriteIAMBroadGrants(ctx, []map[string]any{
		makeRow(principalA, "fact-a-2"),
	}, scopeID, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(gen-2) error = %v", err)
	}
	if err := writer.RetractIAMBroadGrants(ctx, []string{scopeID}, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractIAMBroadGrants(gen-2) error = %v", err)
	}

	revokedCheck, err := runner.Query(ctx, `
MATCH (p:CloudResource {uid: $p})-[rel:CAN_PERFORM_BROAD]->(n:IAMWildcardScope {uid: $s})
RETURN count(rel) AS edges`,
		map[string]any{"p": principalB, "s": sharedScopeUID})
	if err != nil {
		t.Fatalf("query revoked principalB edge: %v", err)
	}
	if len(revokedCheck) != 1 || revokedCheck[0]["edges"].(int64) != 0 {
		t.Fatalf("revoked principalB gen-1 CAN_PERFORM_BROAD edge leaked across shared node: %+v", revokedCheck)
	}

	keptCheck, err := runner.Query(ctx, `
MATCH (p:CloudResource {uid: $p})-[rel:CAN_PERFORM_BROAD]->(n:IAMWildcardScope {uid: $s})
RETURN count(rel) AS edges, n.generation_id AS node_gen, rel.generation_id AS rel_gen`,
		map[string]any{"p": principalA, "s": sharedScopeUID})
	if err != nil {
		t.Fatalf("query surviving principalA edge: %v", err)
	}
	if len(keptCheck) != 1 || keptCheck[0]["edges"].(int64) != 1 || keptCheck[0]["node_gen"] != "gen-2" || keptCheck[0]["rel_gen"] != "gen-2" {
		t.Fatalf("surviving principalA gen-2 edge + shared node corrupted: %+v", keptCheck)
	}

	// Same-generation recommit shrink in gen-2: scope-wide retract BEFORE write removes principalA's gen-2 grant when shrunk to empty.
	if err := writer.RetractScopeIAMBroadGrants(ctx, []string{scopeID}, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIAMBroadGrants(gen-2) error = %v", err)
	}
	afterScopeSweep, err := runner.Query(ctx, `
MATCH (p:CloudResource {uid: $p})-[rel:CAN_PERFORM_BROAD]->(n:IAMWildcardScope {uid: $s})
RETURN count(rel) AS edges`,
		map[string]any{"p": principalA, "s": sharedScopeUID})
	if err != nil {
		t.Fatalf("query after RetractScopeIAMBroadGrants(gen-2): %v", err)
	}
	if len(afterScopeSweep) != 1 || afterScopeSweep[0]["edges"].(int64) != 0 {
		t.Fatalf("same-gen RetractScopeIAMBroadGrants left stale gen-2 edge: %+v", afterScopeSweep)
	}
}
