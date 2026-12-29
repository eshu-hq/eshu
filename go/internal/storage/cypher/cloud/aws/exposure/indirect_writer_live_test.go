// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package exposure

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

	authToken := neo4jdriver.NoAuth()
	if username := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); username != "" {
		authToken = neo4jdriver.BasicAuth(username, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, authToken)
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

func (r *exposureBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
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
	backendAStale := "aws:12305001:us-east-1:aws_ec2_instance:i-retract-stale-" + suffix
	backendAKept := "aws:12305001:us-east-1:aws_ec2_instance:i-retract-kept-" + suffix
	backendANew := "aws:12305001:us-east-1:aws_ec2_instance:i-retract-new-" + suffix
	entryA := "aws:12305001:us-east-1:aws_elbv2_load_balancer:alb-retract-" + suffix
	backendB := "aws:12305999:us-east-1:aws_ec2_instance:i-keep-" + suffix
	entryB := "aws:12305999:us-east-1:aws_elbv2_load_balancer:alb-keep-" + suffix
	missingUID := "aws:12305001:us-east-1:aws_ec2_instance:i-missing-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{backendAStale, backendAKept, backendANew, entryA, backendB, entryB, missingUID}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{backendAStale, backendAKept, backendANew, entryA, backendB, entryB}},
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
			"uid":                 uid,
			"indirectly_exposed":  true,
			"state":               "indirectly_exposed",
			"reason":              "exposed_behind_alb_target",
			"entry_point_uid":     entry,
			"hop_count":           int64(3),
			"via_uids":            []string{"lis-1", "tg-1"},
			"waf_posture":         "no_waf",
			"origin_bypass_risk":  true,
			"exposure_tier":       "PUBLIC-VIA-LB+REACHABLE",
			"open_internet_ports": []int64{443},
			"source_fact_id":      factID,
		}
	}

	// Gen N-1: write stale + kept items for scopeA (plus missing node check) and sibling scopeB.
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{
		edgeRow(backendAStale, entryA, "f-ea-stale"),
		edgeRow(backendAKept, entryA, "f-ea-kept"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeA gen-1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{
		nodeRow(backendAStale, entryA, "f-na-stale"),
		nodeRow(backendAKept, entryA, "f-na-kept"),
		nodeRow(missingUID, entryA, "f-miss"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeA gen-1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{edgeRow(backendB, entryB, "f-eb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeB gen-1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{nodeRow(backendB, entryB, "f-nb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeB gen-1) error = %v", err)
	}

	missingRows, err := runner.Run(ctx, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": missingUID})
	if err != nil {
		t.Fatalf("check missing node count: %v", err)
	}
	if len(missingRows) != 1 || missingRows[0]["cnt"].(int64) != 0 {
		t.Fatalf("WriteIndirectExposureNodes fabricated missing CloudResource node: %+v", missingRows)
	}

	// Gen N (write-then-retract): write kept + new items under gen-2, then retract stale (<> gen-2).
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{
		edgeRow(backendAKept, entryA, "f-ea-kept-2"),
		edgeRow(backendANew, entryA, "f-ea-new-2"),
	}, scopeA, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeA gen-2) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{
		nodeRow(backendAKept, entryA, "f-na-kept-2"),
		nodeRow(backendANew, entryA, "f-na-new-2"),
	}, scopeA, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeA gen-2) error = %v", err)
	}
	if err := writer.RetractIndirectExposureEdges(ctx, []string{scopeA}, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureEdges(scopeA gen-2) error = %v", err)
	}
	if err := writer.RetractIndirectExposureNodes(ctx, []string{scopeA}, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureNodes(scopeA gen-2) error = %v", err)
	}

	staleEdgeCheck, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS cnt`, map[string]any{"b": backendAStale, "e": entryA})
	if err != nil {
		t.Fatalf("query stale gen-1 EXPOSED_VIA edge: %v", err)
	}
	if len(staleEdgeCheck) != 1 || staleEdgeCheck[0]["cnt"].(int64) != 0 {
		t.Fatalf("gen-1 stale EXPOSED_VIA edge count after gen-2 retract = %+v, want 0", staleEdgeCheck)
	}
	staleNodeCheck, err := runner.Run(ctx, `
MATCH (c:CloudResource {uid: $uid})
RETURN c.uid AS uid, c.indirectly_exposed AS exposed, c.indirect_exposure_scope_id AS scope_id, c.indirect_exposure_generation_id AS gen_id, c.indirect_exposure_tier AS ind_tier, c.exposure_tier AS tier, c.open_internet_ports AS ports`, map[string]any{"uid": backendAStale})
	if err != nil {
		t.Fatalf("query retracted backendAStale node: %v", err)
	}
	if len(staleNodeCheck) != 1 || staleNodeCheck[0]["exposed"] != nil || staleNodeCheck[0]["scope_id"] != nil || staleNodeCheck[0]["gen_id"] != nil || staleNodeCheck[0]["ind_tier"] != nil || staleNodeCheck[0]["tier"] != nil || staleNodeCheck[0]["ports"] != nil {
		t.Fatalf("expected surviving CloudResource %s with gen-1 indirect_exposure_* and exposure_tier/open_internet_ports removed, got %+v", backendAStale, staleNodeCheck)
	}

	for _, uid := range []string{backendAKept, backendANew} {
		surviving, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS edges, r.generation_id AS rel_gen, b.indirectly_exposed AS exposed, b.indirect_exposure_generation_id AS node_gen, b.indirect_exposure_tier AS ind_tier, b.exposure_tier AS tier, b.open_internet_ports AS ports`,
			map[string]any{"b": uid, "e": entryA})
		if err != nil {
			t.Fatalf("query surviving gen-2 indirect exposure for %s: %v", uid, err)
		}
		if len(surviving) != 1 || surviving[0]["edges"].(int64) != 1 || surviving[0]["rel_gen"] != "gen-2" ||
			surviving[0]["exposed"] != true || surviving[0]["node_gen"] != "gen-2" ||
			surviving[0]["ind_tier"] != "PUBLIC-VIA-LB+REACHABLE" || surviving[0]["tier"] != "PUBLIC-VIA-LB+REACHABLE" ||
			len(surviving[0]["ports"].([]any)) != 1 || surviving[0]["ports"].([]any)[0].(int64) != 443 {
			t.Fatalf("gen-2 indirect exposure for %s did not survive retract intact: %+v", uid, surviving)
		}
	}

	// Gen N+1 empty generation: retract with gen-3 sweeps all gen-2 edges and node properties cleanly.
	if err := writer.RetractIndirectExposureEdges(ctx, []string{scopeA}, "gen-3", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureEdges(scopeA gen-3) error = %v", err)
	}
	if err := writer.RetractIndirectExposureNodes(ctx, []string{scopeA}, "gen-3", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureNodes(scopeA gen-3) error = %v", err)
	}

	retractedEdges, err := runner.Run(ctx, `
MATCH (:CloudResource)-[r:EXPOSED_VIA]->(:CloudResource)
WHERE r.scope_id = $scope AND r.evidence_source = $src
RETURN count(r) AS cnt`, map[string]any{"scope": scopeA, "src": IndirectExposureEvidenceSource})
	if err != nil {
		t.Fatalf("query retracted EXPOSED_VIA edges: %v", err)
	}
	if len(retractedEdges) != 1 || retractedEdges[0]["cnt"].(int64) != 0 {
		t.Fatalf("scopeA EXPOSED_VIA count after empty-gen retract = %+v, want 0", retractedEdges)
	}

	for _, uid := range []string{backendAKept, backendANew} {
		nodeCheck, err := runner.Run(ctx, `
MATCH (c:CloudResource {uid: $uid})
RETURN c.uid AS uid, c.indirectly_exposed AS exposed, c.indirect_exposure_scope_id AS scope_id, c.indirect_exposure_tier AS ind_tier, c.exposure_tier AS tier, c.open_internet_ports AS ports`, map[string]any{"uid": uid})
		if err != nil {
			t.Fatalf("query retracted %s node: %v", uid, err)
		}
		if len(nodeCheck) != 1 || nodeCheck[0]["exposed"] != nil || nodeCheck[0]["scope_id"] != nil || nodeCheck[0]["ind_tier"] != nil || nodeCheck[0]["tier"] != nil || nodeCheck[0]["ports"] != nil {
			t.Fatalf("expected surviving CloudResource %s with indirect_exposure_* and exposure_tier/open_internet_ports removed after gen-3, got %+v", uid, nodeCheck)
		}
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

// TestIndirectExposureWriterLiveSameGenRefreshShrink proves that when exposure
// shrinks within the same generation (sameGenRefresh=true), running
// RetractScopeIndirectExposureEdges + RetractScopeIndirectExposureNodes BEFORE
// writing the shrunk gen-1 set removes stale gen-1 EXPOSED_VIA edges and
// indirect_exposure_* properties cleanly while keeping retained gen-1 exposure
// and sibling scopes intact.
func TestIndirectExposureWriterLiveSameGenRefreshShrink(t *testing.T) {
	ctx := context.Background()
	runner := openExposureBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	scopeA := "aws:12305003:us-east-1:elbv2:" + suffix
	scopeB := "aws:12305998:us-east-1:elbv2:" + suffix
	backendAKept := "aws:12305003:us-east-1:aws_ec2_instance:i-samegen-kept-" + suffix
	backendAShrunk := "aws:12305003:us-east-1:aws_ec2_instance:i-samegen-shrunk-" + suffix
	entryA := "aws:12305003:us-east-1:aws_elbv2_load_balancer:alb-samegen-" + suffix
	backendB := "aws:12305998:us-east-1:aws_ec2_instance:i-samegen-other-" + suffix
	entryB := "aws:12305998:us-east-1:aws_elbv2_load_balancer:alb-samegen-other-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{backendAKept, backendAShrunk, entryA, backendB, entryB}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{backendAKept, backendAShrunk, entryA, backendB, entryB}},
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
			"uid":                 uid,
			"indirectly_exposed":  true,
			"state":               "indirectly_exposed",
			"reason":              "exposed_behind_alb_target",
			"entry_point_uid":     entry,
			"hop_count":           int64(3),
			"via_uids":            []string{"lis-1", "tg-1"},
			"waf_posture":         "no_waf",
			"origin_bypass_risk":  true,
			"exposure_tier":       "PUBLIC-VIA-LB+REACHABLE",
			"open_internet_ports": []int64{443},
			"source_fact_id":      factID,
		}
	}

	// Attempt 1 in gen-1: both backendAKept and backendAShrunk are exposed in scopeA, plus sibling scopeB.
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{
		edgeRow(backendAKept, entryA, "f-e-kept-1"),
		edgeRow(backendAShrunk, entryA, "f-e-shrunk-1"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(gen-1 attempt 1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{
		nodeRow(backendAKept, entryA, "f-n-kept-1"),
		nodeRow(backendAShrunk, entryA, "f-n-shrunk-1"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(gen-1 attempt 1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{edgeRow(backendB, entryB, "f-eb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(scopeB gen-1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{nodeRow(backendB, entryB, "f-nb")}, scopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(scopeB gen-1) error = %v", err)
	}

	// Attempt 2 in gen-1 (same-gen recommit shrink): scope-wide retract BEFORE writing shrunk gen-1 set (backendAKept only).
	if err := writer.RetractScopeIndirectExposureEdges(ctx, []string{scopeA}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureEdges(scopeA gen-1) error = %v", err)
	}
	if err := writer.RetractScopeIndirectExposureNodes(ctx, []string{scopeA}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureNodes(scopeA gen-1) error = %v", err)
	}
	if err := writer.WriteIndirectExposureEdges(ctx, []map[string]any{
		edgeRow(backendAKept, entryA, "f-e-kept-2"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges(gen-1 attempt 2) error = %v", err)
	}
	if err := writer.WriteIndirectExposureNodes(ctx, []map[string]any{
		nodeRow(backendAKept, entryA, "f-n-kept-2"),
	}, scopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(gen-1 attempt 2) error = %v", err)
	}

	shrunkEdgeCheck, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS cnt`, map[string]any{"b": backendAShrunk, "e": entryA})
	if err != nil {
		t.Fatalf("query shrunk backendAShrunk edge: %v", err)
	}
	if len(shrunkEdgeCheck) != 1 || shrunkEdgeCheck[0]["cnt"].(int64) != 0 {
		t.Fatalf("stale same-gen EXPOSED_VIA edge survived shrink: %+v", shrunkEdgeCheck)
	}

	shrunkNodeCheck, err := runner.Run(ctx, `
MATCH (c:CloudResource {uid: $uid})
RETURN c.indirectly_exposed AS exposed, c.indirect_exposure_scope_id AS scope_id, c.indirect_exposure_generation_id AS gen_id, c.indirect_exposure_tier AS ind_tier, c.exposure_tier AS tier, c.open_internet_ports AS ports`,
		map[string]any{"uid": backendAShrunk})
	if err != nil {
		t.Fatalf("query shrunk backendAShrunk node: %v", err)
	}
	if len(shrunkNodeCheck) != 1 || shrunkNodeCheck[0]["exposed"] != nil || shrunkNodeCheck[0]["scope_id"] != nil || shrunkNodeCheck[0]["gen_id"] != nil || shrunkNodeCheck[0]["ind_tier"] != nil || shrunkNodeCheck[0]["tier"] != nil || shrunkNodeCheck[0]["ports"] != nil {
		t.Fatalf("stale same-gen indirect_exposure_* / exposure_tier properties survived shrink on %s: %+v", backendAShrunk, shrunkNodeCheck)
	}

	keptCheck, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS edges, r.generation_id AS rel_gen, b.indirectly_exposed AS exposed, b.indirect_exposure_generation_id AS node_gen, b.indirect_exposure_tier AS ind_tier, b.exposure_tier AS tier, b.open_internet_ports AS ports`,
		map[string]any{"b": backendAKept, "e": entryA})
	if err != nil {
		t.Fatalf("query retained gen-1 indirect exposure for %s: %v", backendAKept, err)
	}
	if len(keptCheck) != 1 || keptCheck[0]["edges"].(int64) != 1 || keptCheck[0]["rel_gen"] != "gen-1" ||
		keptCheck[0]["exposed"] != true || keptCheck[0]["node_gen"] != "gen-1" ||
		keptCheck[0]["ind_tier"] != "PUBLIC-VIA-LB+REACHABLE" || keptCheck[0]["tier"] != "PUBLIC-VIA-LB+REACHABLE" ||
		len(keptCheck[0]["ports"].([]any)) != 1 || keptCheck[0]["ports"].([]any)[0].(int64) != 443 {
		t.Fatalf("retained gen-1 indirect exposure corrupted after shrink: %+v", keptCheck)
	}

	siblingCheck, err := runner.Run(ctx, `
MATCH (b:CloudResource {uid: $b})-[r:EXPOSED_VIA]->(e:CloudResource {uid: $e})
RETURN count(r) AS edges, b.indirectly_exposed AS exposed`,
		map[string]any{"b": backendB, "e": entryB})
	if err != nil {
		t.Fatalf("query sibling scopeB indirect exposure: %v", err)
	}
	if len(siblingCheck) != 1 || siblingCheck[0]["edges"].(int64) != 1 || siblingCheck[0]["exposed"] != true {
		t.Fatalf("sibling scopeB corrupted by scopeA same-gen shrink: %+v", siblingCheck)
	}
}
