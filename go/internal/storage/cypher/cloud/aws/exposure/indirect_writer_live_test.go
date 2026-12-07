// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package exposure

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type exposureBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openExposureBoltRunner(t *testing.T) *exposureBoltRunner {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_nornicdb_answer_truth")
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
	runner := &exposureBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *exposureBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *exposureBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *exposureBoltRunner) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *exposureBoltRunner) runCypher(ctx context.Context, cypher string, params map[string]any) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: params})
}

func (r *exposureBoltRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

// TestIndirectExposureWriterLiveRetractParity proves IndirectExposureWriter's
// EXPOSED_VIA edge writes/retracts and disjoint indirect_exposure_* node
// property writes/retracts against a real Neo4j backend: missing CloudResource
// nodes are never created, retracting scopeA removes only scopeA's EXPOSED_VIA
// edges and indirect_exposure_* properties while keeping CloudResource nodes
// and sibling scopeB indirect exposure intact.
func TestIndirectExposureWriterLiveRetractParity(t *testing.T) {
	ctx := context.Background()
	runner := openExposureBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	scopeA := "aws:12305001:us-east-1:elbv2:" + suffix
	scopeB := "aws:12305999:us-east-1:elbv2:" + suffix
	backendA := "aws:12305001:us-east-1:aws_ec2_instance:i-retract-" + suffix
	entryA := "aws:12305001:us-east-1:aws_elbv2_load_balancer:alb-retract-" + suffix
	backendB := "aws:12305999:us-east-1:aws_ec2_instance:i-keep-" + suffix
	entryB := "aws:12305999:us-east-1:aws_elbv2_load_balancer:alb-keep-" + suffix
	missingUID := "aws:12305001:us-east-1:aws_ec2_instance:i-missing-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{backendA, entryA, backendB, entryB, missingUID}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{backendA, entryA, backendB, entryB}},
	); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	writer := NewIndirectExposureWriter(runner, runner, 2)
	edgeRow := func(backend, entry, factID string) map[string]any {
		return map[string]any{
			"backend_uid":        backend,
			"entry_point_uid":    entry,
			"exposure_mode":      "alb_target",
			"via_uids":           []string{"lis-1", "tg-1"},
			"hop_count":          int64(3),
			"port":               int64(443),
			"protocol":           "HTTPS",
			"waf_posture":        "no_waf",
			"origin_bypass_risk": true,
			"resolution_mode":    "relationship_chain",
			"source_fact_ids":    []string{factID},
		}
	}
	nodeRow := func(uid, entry, factID string) map[string]any {
		return map[string]any{
			"uid":                uid,
			"indirectly_exposed": true,
			"state":              "indirectly_exposed",
			"reason":             "exposed_behind_alb_target",
			"entry_point_uid":    entry,
			"hop_count":          int64(3),
			"via_uids":           []string{"lis-1", "tg-1"},
			"waf_posture":        "no_waf",
			"origin_bypass_risk": true,
			"source_fact_id":     factID,
		}
	}

	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{edgeRow(backendA, entryA, "f-ea")}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeA) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{nodeRow(backendA, entryA, "f-na"), nodeRow(missingUID, entryA, "f-miss")}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeA) error = %v", err)
	}
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{edgeRow(backendB, entryB, "f-eb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeB) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{nodeRow(backendB, entryB, "f-nb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeB) error = %v", err)
	}

	missingRows, err := runner.Run(ctx, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": missingUID})
	if err != nil {
		t.Fatalf("check missing node count: %v", err)
	}
	if len(missingRows) != 1 || missingRows[0]["cnt"].(int64) != 0 {
		t.Fatalf("WriteIndirectExposureNodes fabricated missing CloudResource node: %+v", missingRows)
	}

	if err := writer.RetractIndirectExposureEdges(ctx, []string{scopeA}, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureEdges(scopeA) error = %v", err)
	}
	if err := writer.RetractIndirectExposureNodes(ctx, []string{scopeA}, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureNodes(scopeA) error = %v", err)
	}

	retractedEdges, err := runner.Run(ctx, `
MATCH (:CloudResource)-[r:EXPOSED_VIA]->(:CloudResource)
WHERE r.scope_id = $scope AND r.evidence_source = $src
RETURN count(r) AS cnt`, map[string]any{"scope": scopeA, "src": IndirectExposureEvidenceSource})
	if err != nil {
		t.Fatalf("query retracted EXPOSED_VIA edges: %v", err)
	}
	if len(retractedEdges) != 1 || retractedEdges[0]["cnt"].(int64) != 0 {
		t.Fatalf("scopeA EXPOSED_VIA count after retract = %+v, want 0", retractedEdges)
	}

	nodeCheck, err := runner.Run(ctx, `
MATCH (c:CloudResource {uid: $uid})
RETURN c.uid AS uid, c.indirectly_exposed AS exposed, c.indirect_exposure_scope_id AS scope_id`, map[string]any{"uid": backendA})
	if err != nil {
		t.Fatalf("query retracted backendA node: %v", err)
	}
	if len(nodeCheck) != 1 || nodeCheck[0]["exposed"] != nil || nodeCheck[0]["scope_id"] != nil {
		t.Fatalf("expected surviving CloudResource %s with indirect_exposure_* properties removed, got %+v", backendA, nodeCheck)
	}

	keptCheck, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS edges, b.indirectly_exposed AS exposed, b.indirect_exposure_scope_id AS scope_id`,
		map[string]any{"b": backendB, "e": entryB})
	if err != nil {
		t.Fatalf("query surviving scopeB indirect exposure: %v", err)
	}
	if len(keptCheck) != 1 || keptCheck[0]["edges"].(int64) != 1 || keptCheck[0]["exposed"] != true || keptCheck[0]["scope_id"] != scopeB {
		t.Fatalf("sibling scopeB indirect exposure did not survive retract intact: %+v", keptCheck)
	}
}
