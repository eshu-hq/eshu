// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package cloudflare

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type cloudflareBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openCloudflareBoltRunner(t *testing.T) *cloudflareBoltRunner {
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

	auth := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); user != "" {
		auth = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, auth)
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	runner := &cloudflareBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *cloudflareBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *cloudflareBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *cloudflareBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *cloudflareBoltRunner) runCypher(ctx context.Context, cypher string, params map[string]any) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: params})
}

func (r *cloudflareBoltRunner) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

func (r *cloudflareBoltRunner) ProfilePlan(ctx context.Context, accessMode neo4jdriver.AccessMode, cypher string, params map[string]any) ([]string, int64, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   accessMode,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		return nil, 0, err
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		return nil, 0, err
	}
	profile := summary.Profile()
	if profile == nil {
		return nil, 0, fmt.Errorf("missing Neo4j profile output")
	}
	var ops []string
	var totalHits int64
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		ops = append(ops, fmt.Sprintf("%s(hits=%d,rows=%d,identifiers=%v)", p.Operator(), p.DbHits(), p.Records(), p.Identifiers()))
		totalHits += p.DbHits()
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(profile)
	return ops, totalHits, nil
}

func TestCloudflareWriterLiveProjectionRetractionAndProfile(t *testing.T) {
	ctx := context.Background()
	runner := openCloudflareBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		scope1          = "cloudflare:cf-12303-live-1:global"
		scope2          = "cloudflare:cf-12303-live-2:global"
		albUID1         = "aws:123030001:us-east-1:aws_elbv2_load_balancer:alb-1"
		albUID2         = "aws:123030001:us-east-1:aws_elbv2_load_balancer:alb-2"
		cfDistUID       = "aws:123030001:us-east-1:aws_cloudfront_distribution:cf-1"
		absentOriginUID = "aws:123030001:us-east-1:aws_elbv2_load_balancer:does-not-exist"
	)
	cfDNS1 := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, "cloudflare:cf-12303-live-1:global:cloudflare_dns_record:z-1/rec-1").CloudResourceUID
	cfDNS2 := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, "cloudflare:cf-12303-live-1:global:cloudflare_dns_record:z-1/rec-2").CloudResourceUID
	cfDNSOther := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, "cloudflare:cf-12303-live-2:global:cloudflare_dns_record:z-2/rec-other").CloudResourceUID

	decoyUIDs := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		decoyUIDs = append(decoyUIDs, fmt.Sprintf("aws:123030999:us-east-1:aws_ec2_instance:decoy-%03d", i))
	}
	allUIDs := append([]string{albUID1, albUID2, cfDistUID, absentOriginUID, cfDNS1, cfDNS2, cfDNSOther}, decoyUIDs...)
	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": allUIDs})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid`,
		map[string]any{"uids": append([]string{albUID1, albUID2, cfDistUID, cfDNS1, cfDNS2, cfDNSOther}, decoyUIDs...)},
	); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	// Verify cloud_resource_cloudflare_scope_id index is absent (retraction scopes on edge properties, not node scalars).
	idxRows, err := runner.Query(ctx, `SHOW INDEXES YIELD name WHERE name = 'cloud_resource_cloudflare_scope_id' RETURN name`, nil)
	if err != nil {
		t.Fatalf("SHOW INDEXES: %v", err)
	}
	if len(idxRows) != 0 {
		t.Fatalf("cloud_resource_cloudflare_scope_id index rows = %d, want 0", len(idxRows))
	}

	writer := NewCloudflareGraphWriter(runner, 100)
	gen1PropsScope1 := []map[string]any{
		{
			"uid":                  cfDNS1,
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "bypass_risk",
			"origin_bypass_risk":   true,
			"origin_bypass_reason": "internet_sg_without_edge_header",
			"matched_origin_uid":   albUID1,
		},
		{
			"uid":                  cfDNS2,
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "unknown",
			"origin_bypass_risk":   false,
			"origin_bypass_reason": "origin_bypass_check_not_applicable_to_origin_type",
			"matched_origin_uid":   cfDistUID,
		},
	}
	gen1EdgesScope1 := []map[string]any{
		{
			"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID1, "target_uid": cfDNS1,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
		},
		{
			"relationship_type": string(edgetype.RoutesTo), "source_uid": cfDNS1, "target_uid": albUID1,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
		},
		{
			"relationship_type": string(edgetype.FrontedBy), "source_uid": cfDistUID, "target_uid": cfDNS2,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "unknown", "origin_bypass_risk": false, "origin_bypass_reason": "origin_bypass_check_not_applicable_to_origin_type",
		},
		{
			"relationship_type": string(edgetype.RoutesTo), "source_uid": cfDNS2, "target_uid": cfDistUID,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "unknown", "origin_bypass_risk": false, "origin_bypass_reason": "origin_bypass_check_not_applicable_to_origin_type",
		},
		// Absent origin must be ignored cleanly by MATCH-MATCH-MERGE without fabricating a node.
		{
			"relationship_type": string(edgetype.RoutesTo), "source_uid": cfDNS1, "target_uid": absentOriginUID,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "unknown", "origin_bypass_risk": false, "origin_bypass_reason": "no_matching_origin",
		},
	}

	// Write gen-1 twice to prove idempotency, plus unrelated scope2 edges.
	for attempt := 0; attempt < 2; attempt++ {
		if err := writer.WriteCloudflareNodeProperties(ctx, gen1PropsScope1, scope1, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareNodeProperties(scope1 attempt %d): %v", attempt, err)
		}
		if err := writer.WriteCloudflareEdges(ctx, gen1EdgesScope1, scope1, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareEdges(scope1 attempt %d): %v", attempt, err)
		}
	}
	if err := writer.WriteCloudflareNodeProperties(ctx, []map[string]any{{
		"uid": cfDNSOther, "provider": "cloudflare", "proxied": true,
		"origin_bypass_state": "protected", "origin_bypass_risk": false,
		"origin_bypass_reason": "restricted_to_cloudflare_cidrs", "matched_origin_uid": albUID2,
	}}, scope2, "gen-other", EvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareNodeProperties(scope2): %v", err)
	}
	if err := writer.WriteCloudflareEdges(ctx, []map[string]any{
		{
			"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID2, "target_uid": cfDNSOther,
			"provider": "cloudflare", "account_id": "cf-12303-live-2", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
		},
		{
			"relationship_type": string(edgetype.RoutesTo), "source_uid": cfDNSOther, "target_uid": albUID2,
			"provider": "cloudflare", "account_id": "cf-12303-live-2", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
		},
	}, scope2, "gen-other", EvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareEdges(scope2): %v", err)
	}

	absentRows, err := runner.Query(ctx, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": absentOriginUID})
	if err != nil || absentRows[0]["cnt"].(int64) != 0 {
		t.Fatalf("fabricated absent origin node count=%v err=%v", absentRows, err)
	}

	// Verify PROFILE of both retraction queries uses relationship-type scan (never NodeByLabelScan or AllNodesScan).
	retractOps, retractHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractCloudflareEdgesCypher, map[string]any{"scope_ids": []string{"never-exists"}, "evidence_source": EvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE RetractCloudflareEdgesCypher: %v", err)
	}
	staleOps, staleHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractStaleCloudflareEdgesCypher, map[string]any{"scope_id": "never-exists", "generation_id": "gen-1", "evidence_source": EvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE RetractStaleCloudflareEdgesCypher: %v", err)
	}
	t.Logf("Neo4j PROFILE RetractCloudflareEdges hits=%d ops=%s", retractHits, strings.Join(retractOps, " -> "))
	t.Logf("Neo4j PROFILE RetractStaleCloudflareEdges hits=%d ops=%s", staleHits, strings.Join(staleOps, " -> "))
	for name, ops := range map[string][]string{
		"RetractCloudflareEdges":      retractOps,
		"RetractStaleCloudflareEdges": staleOps,
	} {
		joined := strings.Join(ops, " ")
		if !strings.Contains(joined, "DirectedRelationshipTypeScan") && !strings.Contains(joined, "UnionRelationshipTypeScan") && !strings.Contains(joined, "RelationshipTypeScan") {
			t.Errorf("%s PROFILE missing relationship type scan: %s", name, joined)
		}
		if strings.Contains(joined, "AllNodesScan") || strings.Contains(joined, "NodeByLabelScan") || strings.Contains(joined, "AllRelationshipsScan") {
			t.Errorf("%s PROFILE performed full scan: %s", name, joined)
		}
	}

	// Same-generation refresh retraction: RetractCloudflareEdges drops stale albUID1 edges before rewriting albUID2.
	if err := writer.RetractCloudflareEdges(ctx, []string{scope1}, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("RetractCloudflareEdges(same-gen): %v", err)
	}
	refreshedGen1Edges := []map[string]any{
		{
			"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID2, "target_uid": cfDNS1,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
		},
		{
			"relationship_type": string(edgetype.RoutesTo), "source_uid": cfDNS1, "target_uid": albUID2,
			"provider": "cloudflare", "account_id": "cf-12303-live-1", "resolution_mode": ResolutionModeHostnameExact,
			"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
		},
		gen1EdgesScope1[2],
		gen1EdgesScope1[3],
	}
	if err := writer.WriteCloudflareEdges(ctx, refreshedGen1Edges, scope1, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareEdges(same-gen refresh): %v", err)
	}

	// Generation rollover retraction: gen-2 writes only cfDNS1 -> RetractStaleCloudflareEdges deletes gen-1 cfDNS2 edges.
	if err := writer.WriteCloudflareNodeProperties(ctx, gen1PropsScope1[:1], scope1, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareNodeProperties(gen-2): %v", err)
	}
	if err := writer.WriteCloudflareEdges(ctx, refreshedGen1Edges[:2], scope1, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareEdges(gen-2): %v", err)
	}
	if err := writer.RetractStaleCloudflareEdges(ctx, scope1, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleCloudflareEdges(gen-2): %v", err)
	}

	checkRows, err := runner.Query(ctx, `
OPTIONAL MATCH (d1:CloudResource {uid: $dns1})-[r1:FRONTED_BY|ROUTES_TO]-(o1:CloudResource) WHERE r1.scope_id = $s1
OPTIONAL MATCH (d1)-[rOldAlb:FRONTED_BY|ROUTES_TO]-(:CloudResource {uid: $alb1})
OPTIONAL MATCH (d2:CloudResource {uid: $dns2})-[r2:FRONTED_BY|ROUTES_TO]-(:CloudResource)
OPTIONAL MATCH (dOther:CloudResource {uid: $other})-[rOther:FRONTED_BY|ROUTES_TO]-(:CloudResource)
RETURN count(DISTINCT r1) AS dns1_edges,
       collect(DISTINCT o1.uid) AS dns1_targets,
       count(DISTINCT rOldAlb) AS stale_alb1_edges,
       count(DISTINCT r2) AS dns2_stale_edges,
       count(DISTINCT rOther) AS other_scope_edges`,
		map[string]any{"dns1": cfDNS1, "dns2": cfDNS2, "other": cfDNSOther, "alb1": albUID1, "s1": scope1})
	if err != nil {
		t.Fatalf("verify graph state: %v", err)
	}
	row := checkRows[0]
	if row["dns1_edges"].(int64) != 2 || row["stale_alb1_edges"].(int64) != 0 ||
		row["dns2_stale_edges"].(int64) != 0 || row["other_scope_edges"].(int64) != 2 {
		t.Fatalf("unexpected post-retraction graph state: %+v", row)
	}

	t.Run("shared_uid_cross_scope_retraction_and_no_stub_resurrection", func(t *testing.T) {
		const (
			scopeA       = "cloudflare:cf-12303-shared-a:global"
			scopeB       = "cloudflare:cf-12303-shared-b:global"
			retractedUID = "cloudflare:cf-12303-shared:global:cloudflare_dns_record:dead-node"
		)
		sharedDNSUID := cloudinventory.ResolveProviderIdentity(
			cloudinventory.ProviderCloudflare,
			"cloudflare:cf-12303-shared:global:cloudflare_dns_record:z-shared/rec-shared",
		).CloudResourceUID

		t.Cleanup(func() {
			_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
				map[string]any{"uids": []string{sharedDNSUID, retractedUID}})
		})
		_ = runner.runCypher(ctx, `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{sharedDNSUID, retractedUID}})

		if err := runner.runCypher(ctx, `
MERGE (c:CloudResource {uid: $uid})
SET c.id = $uid`, map[string]any{"uid": sharedDNSUID}); err != nil {
			t.Fatalf("seed shared CloudResource node: %v", err)
		}

		sharedProps := []map[string]any{{
			"uid":                  sharedDNSUID,
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "bypass_risk",
			"origin_bypass_risk":   true,
			"origin_bypass_reason": "internet_sg_without_edge_header",
			"matched_origin_uid":   albUID1,
		}}
		if err := writer.WriteCloudflareNodeProperties(ctx, sharedProps, scopeA, "gen-a1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareNodeProperties(scopeA): %v", err)
		}
		if err := writer.WriteCloudflareEdges(ctx, []map[string]any{
			{
				"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID1, "target_uid": sharedDNSUID,
				"provider": "cloudflare", "account_id": "cf-shared", "resolution_mode": ResolutionModeHostnameExact,
				"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
			},
			{
				"relationship_type": string(edgetype.RoutesTo), "source_uid": sharedDNSUID, "target_uid": albUID1,
				"provider": "cloudflare", "account_id": "cf-shared", "resolution_mode": ResolutionModeHostnameExact,
				"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
			},
		}, scopeA, "gen-a1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareEdges(scopeA): %v", err)
		}

		// Scope B writes properties + edges for the EXACT SAME sharedDNSUID.
		sharedPropsB := []map[string]any{{
			"uid":                  sharedDNSUID,
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "protected",
			"origin_bypass_risk":   false,
			"origin_bypass_reason": "restricted_to_cloudflare_cidrs",
			"matched_origin_uid":   albUID2,
		}}
		if err := writer.WriteCloudflareNodeProperties(ctx, sharedPropsB, scopeB, "gen-b1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareNodeProperties(scopeB): %v", err)
		}
		if err := writer.WriteCloudflareEdges(ctx, []map[string]any{
			{
				"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID2, "target_uid": sharedDNSUID,
				"provider": "cloudflare", "account_id": "cf-shared", "resolution_mode": ResolutionModeHostnameExact,
				"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
			},
			{
				"relationship_type": string(edgetype.RoutesTo), "source_uid": sharedDNSUID, "target_uid": albUID2,
				"provider": "cloudflare", "account_id": "cf-shared", "resolution_mode": ResolutionModeHostnameExact,
				"origin_bypass_state": "protected", "origin_bypass_risk": false, "origin_bypass_reason": "restricted_to_cloudflare_cidrs",
			},
		}, scopeB, "gen-b1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareEdges(scopeB): %v", err)
		}

		// Scope A rolls over to gen-a2 (empty edges) and retracts stale gen-a1 edges.
		if err := writer.RetractStaleCloudflareEdges(ctx, scopeA, "gen-a2", EvidenceSource); err != nil {
			t.Fatalf("RetractStaleCloudflareEdges(scopeA): %v", err)
		}
		sharedState, err := runner.Query(ctx, `
MATCH (d:CloudResource {uid: $uid})
OPTIONAL MATCH (d)-[rA:FRONTED_BY|ROUTES_TO]-(:CloudResource) WHERE rA.scope_id = $scopeA
OPTIONAL MATCH (d)-[rB:FRONTED_BY|ROUTES_TO]-(:CloudResource) WHERE rB.scope_id = $scopeB
RETURN count(DISTINCT d) AS shared_nodes,
       count(DISTINCT rA) AS scope_a_edges,
       count(DISTINCT rB) AS scope_b_edges`,
			map[string]any{"uid": sharedDNSUID, "scopeA": scopeA, "scopeB": scopeB})
		if err != nil {
			t.Fatalf("query shared node/edge state: %v", err)
		}
		sRow := sharedState[0]
		if sRow["shared_nodes"].(int64) != 1 || sRow["scope_a_edges"].(int64) != 0 || sRow["scope_b_edges"].(int64) != 2 {
			t.Fatalf("shared-UID cross-scope retraction leaked or deleted wrong scope: %+v", sRow)
		}

		// Also verify RetractCloudflareEdges on scopeB clears only scopeB edges while leaving the shared node intact.
		if err := writer.RetractCloudflareEdges(ctx, []string{scopeB}, "gen-b1", EvidenceSource); err != nil {
			t.Fatalf("RetractCloudflareEdges(scopeB): %v", err)
		}
		afterBState, err := runner.Query(ctx, `
MATCH (d:CloudResource {uid: $uid})
OPTIONAL MATCH (d)-[rB:FRONTED_BY|ROUTES_TO]-(:CloudResource) WHERE rB.scope_id = $scopeB
RETURN count(DISTINCT d) AS shared_nodes,
       count(DISTINCT rB) AS scope_b_edges`,
			map[string]any{"uid": sharedDNSUID, "scopeB": scopeB})
		if err != nil {
			t.Fatalf("query after scopeB retract: %v", err)
		}
		if afterBState[0]["shared_nodes"].(int64) != 1 || afterBState[0]["scope_b_edges"].(int64) != 0 {
			t.Fatalf("unexpected state after scopeB full retract: %+v", afterBState[0])
		}

		// Writing properties for an absent/retracted CloudResource UID must NOT resurrect a stub node.
		if err := writer.WriteCloudflareNodeProperties(ctx, []map[string]any{{
			"uid":                  retractedUID,
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "unknown",
			"origin_bypass_risk":   false,
			"origin_bypass_reason": "retracted",
			"matched_origin_uid":   "",
		}}, scopeA, "gen-a2", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareNodeProperties(absent): %v", err)
		}
		stubRows, err := runner.Query(ctx, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": retractedUID})
		if err != nil || stubRows[0]["cnt"].(int64) != 0 {
			t.Fatalf("WriteCloudflareNodeProperties resurrected stub CloudResource node: rows=%+v err=%v", stubRows, err)
		}
	})

	t.Run("identical_origin_and_dns_edges_across_scopes_stay_isolated", func(t *testing.T) {
		const (
			scopeA = "cloudflare:cf-12303-ident-a:global"
			scopeB = "cloudflare:cf-12303-ident-b:global"
		)
		identDNSUID := cloudinventory.ResolveProviderIdentity(
			cloudinventory.ProviderCloudflare,
			"cloudflare:cf-12303-ident:global:cloudflare_dns_record:z-ident/rec-ident",
		).CloudResourceUID

		t.Cleanup(func() {
			_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid = $uid DETACH DELETE c`,
				map[string]any{"uid": identDNSUID})
		})
		_ = runner.runCypher(ctx, `
MATCH (c:CloudResource) WHERE c.uid = $uid DETACH DELETE c`,
			map[string]any{"uid": identDNSUID})

		if err := runner.runCypher(ctx, `
MERGE (c:CloudResource {uid: $uid})
SET c.id = $uid`, map[string]any{"uid": identDNSUID}); err != nil {
			t.Fatalf("seed identDNS CloudResource node: %v", err)
		}

		// Both scopes resolve the EXACT SAME identDNSUID to the EXACT SAME albUID1.
		writeBothScopes := func() {
			if err := writer.WriteCloudflareEdges(ctx, []map[string]any{
				{
					"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID1, "target_uid": identDNSUID,
					"provider": "cloudflare", "account_id": "cf-ident-a", "resolution_mode": ResolutionModeHostnameExact,
					"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
				},
				{
					"relationship_type": string(edgetype.RoutesTo), "source_uid": identDNSUID, "target_uid": albUID1,
					"provider": "cloudflare", "account_id": "cf-ident-a", "resolution_mode": ResolutionModeHostnameExact,
					"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
				},
			}, scopeA, "gen-a1", EvidenceSource); err != nil {
				t.Fatalf("WriteCloudflareEdges(scopeA): %v", err)
			}
			if err := writer.WriteCloudflareEdges(ctx, []map[string]any{
				{
					"relationship_type": string(edgetype.FrontedBy), "source_uid": albUID1, "target_uid": identDNSUID,
					"provider": "cloudflare", "account_id": "cf-ident-b", "resolution_mode": ResolutionModeIPUnique,
					"origin_bypass_state": "unknown", "origin_bypass_risk": false, "origin_bypass_reason": "origin_evidence_truncated",
				},
				{
					"relationship_type": string(edgetype.RoutesTo), "source_uid": identDNSUID, "target_uid": albUID1,
					"provider": "cloudflare", "account_id": "cf-ident-b", "resolution_mode": ResolutionModeIPUnique,
					"origin_bypass_state": "unknown", "origin_bypass_risk": false, "origin_bypass_reason": "origin_evidence_truncated",
				},
			}, scopeB, "gen-b1", EvidenceSource); err != nil {
				t.Fatalf("WriteCloudflareEdges(scopeB): %v", err)
			}
		}
		writeBothScopes()

		upsertOps, upsertHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
			fmt.Sprintf(CanonicalCloudflareEdgeUpsertCypherFormat, edgetype.FrontedBy),
			map[string]any{
				"rows": []map[string]any{{
					"source_uid": albUID1, "target_uid": identDNSUID,
					"provider": "cloudflare", "account_id": "cf-ident-a", "resolution_mode": ResolutionModeHostnameExact,
					"origin_bypass_state": "bypass_risk", "origin_bypass_risk": true, "origin_bypass_reason": "internet_sg_without_edge_header",
					"scope_id": scopeA, "generation_id": "gen-a1", "evidence_source": EvidenceSource,
				}},
			})
		if err != nil {
			t.Fatalf("PROFILE WriteCloudflareEdges: %v", err)
		}
		t.Logf("Neo4j PROFILE WriteCloudflareEdges(FRONTED_BY) hits=%d ops=%s", upsertHits, strings.Join(upsertOps, " -> "))
		joinedUpsert := strings.Join(upsertOps, " ")
		if strings.Contains(joinedUpsert, "AllNodesScan") || strings.Contains(joinedUpsert, "NodeByLabelScan") {
			t.Fatalf("WriteCloudflareEdges PROFILE performed full node scan: %s", joinedUpsert)
		}

		assertEdgeCounts := func(phase string, wantAFront, wantARoutes, wantBFront, wantBRoutes int64) {
			t.Helper()
			rows, qErr := runner.Query(ctx, `
MATCH (a:CloudResource {uid: $alb}), (d:CloudResource {uid: $dns})
OPTIONAL MATCH (a)-[fa:FRONTED_BY {scope_id: $scopeA}]->(d)
OPTIONAL MATCH (d)-[ra:ROUTES_TO {scope_id: $scopeA}]->(a)
OPTIONAL MATCH (a)-[fb:FRONTED_BY {scope_id: $scopeB}]->(d)
OPTIONAL MATCH (d)-[rb:ROUTES_TO {scope_id: $scopeB}]->(a)
RETURN count(DISTINCT fa) AS a_front,
       count(DISTINCT ra) AS a_routes,
       count(DISTINCT fb) AS b_front,
       count(DISTINCT rb) AS b_routes,
       collect(DISTINCT fa.generation_id) AS a_front_gens,
       collect(DISTINCT ra.generation_id) AS a_routes_gens`,
				map[string]any{"alb": albUID1, "dns": identDNSUID, "scopeA": scopeA, "scopeB": scopeB})
			if qErr != nil {
				t.Fatalf("%s: query identical-edge counts: %v", phase, qErr)
			}
			r := rows[0]
			if r["a_front"].(int64) != wantAFront || r["a_routes"].(int64) != wantARoutes ||
				r["b_front"].(int64) != wantBFront || r["b_routes"].(int64) != wantBRoutes {
				t.Fatalf("%s: edge counts = %+v, want a=(%d,%d) b=(%d,%d)",
					phase, r, wantAFront, wantARoutes, wantBFront, wantBRoutes)
			}
			if wantAFront > 0 {
				aFrontGens := r["a_front_gens"].([]any)
				aRoutesGens := r["a_routes_gens"].([]any)
				if len(aFrontGens) != 1 || aFrontGens[0] != "gen-a1" || len(aRoutesGens) != 1 || aRoutesGens[0] != "gen-a1" {
					t.Fatalf("%s: scopeA edge generation_id clobbered: front=%v routes=%v", phase, aFrontGens, aRoutesGens)
				}
			}
		}

		assertEdgeCounts("both_scopes_written", 1, 1, 1, 1)

		if err := writer.RetractCloudflareEdges(ctx, []string{scopeB}, "gen-b1", EvidenceSource); err != nil {
			t.Fatalf("RetractCloudflareEdges(scopeB): %v", err)
		}
		assertEdgeCounts("after_retract_cloudflare_edges_scopeB", 1, 1, 0, 0)

		writeBothScopes()
		assertEdgeCounts("after_rewrite_both_scopes", 1, 1, 1, 1)

		if err := writer.RetractStaleCloudflareEdges(ctx, scopeB, "gen-b2", EvidenceSource); err != nil {
			t.Fatalf("RetractStaleCloudflareEdges(scopeB): %v", err)
		}
		assertEdgeCounts("after_retract_stale_scopeB", 1, 1, 0, 0)
	})

	t.Run("waf_ruleset_in_zone_lifecycle_and_dns_isolation", func(t *testing.T) {
		const (
			wafScope1  = "cloudflare:cf-12491-waf-1:global"
			wafScope2  = "cloudflare:cf-12491-waf-2:global"
			absentZone = "cloudflare:cf-12491-waf:global:cloudflare_zone:absent-zone"
			dnsRecUID  = "dns-record:cf-12491-isolation"
			dnsZoneUID = "dns-zone:cf-12491-isolation"
		)
		zoneUID := cloudinventory.ResolveProviderIdentity(
			cloudinventory.ProviderCloudflare,
			"cloudflare:cf-12491-waf:global:cloudflare_zone:z-12491",
		).CloudResourceUID
		wafUID1 := cloudinventory.ResolveProviderIdentity(
			cloudinventory.ProviderCloudflare,
			"cloudflare:cf-12491-waf:global:cloudflare_waf_ruleset:rs-1",
		).CloudResourceUID
		wafUID2 := cloudinventory.ResolveProviderIdentity(
			cloudinventory.ProviderCloudflare,
			"cloudflare:cf-12491-waf:global:cloudflare_waf_ruleset:rs-2",
		).CloudResourceUID

		cleanup := func(c context.Context) {
			_ = runner.runCypher(c, `MATCH (n:CloudResource) WHERE n.uid IN $uids DETACH DELETE n`,
				map[string]any{"uids": []string{zoneUID, wafUID1, wafUID2, absentZone}})
			_ = runner.runCypher(c, `MATCH (r:DNSRecord {id: $rid}) DETACH DELETE r`, map[string]any{"rid": dnsRecUID})
			_ = runner.runCypher(c, `MATCH (z:DNSZone {id: $zid}) DETACH DELETE z`, map[string]any{"zid": dnsZoneUID})
		}
		t.Cleanup(func() { cleanup(context.Background()) })
		cleanup(ctx)

		// Seed Cloudflare zone + WAF CloudResources AND an unrelated DNSRecord-[:IN_ZONE]->DNSZone edge.
		for _, uid := range []string{zoneUID, wafUID1, wafUID2} {
			if err := runner.runCypher(ctx, `MERGE (c:CloudResource {uid: $uid}) SET c.id = $uid`, map[string]any{"uid": uid}); err != nil {
				t.Fatalf("seed %s: %v", uid, err)
			}
		}
		if err := runner.runCypher(ctx, `
MERGE (r:DNSRecord {id: $rid})
MERGE (z:DNSZone {id: $zid})
MERGE (r)-[rel:IN_ZONE {scope_id: $scope}]->(z)
SET rel.evidence_source = 'dns_zone_reducer'`,
			map[string]any{"rid": dnsRecUID, "zid": dnsZoneUID, "scope": wafScope1}); err != nil {
			t.Fatalf("seed unrelated DNS IN_ZONE edge: %v", err)
		}

		// Write WAF properties and IN_ZONE edges twice to prove idempotency; absentZone must not be fabricated.
		wafProps := []map[string]any{{
			"uid":                      wafUID1,
			"provider":                 "cloudflare",
			"zone_id":                  "z-12491",
			"zone_name":                "example.com",
			"zone_uid":                 zoneUID,
			"phase":                    "http_request_firewall_managed",
			"ruleset_kind":             "zone",
			"rule_count":               int64(2),
			"enabled_rule_count":       int64(1),
			"managed_ruleset_refs":     []string{"managed-owasp"},
			"action_counts_json":       `{"block":1}`,
			"rule_summaries_json":      `[{"rule_id":"r1","action":"block","enabled":true}]`,
			"rule_summaries_truncated": true,
		}}
		wafEdges1 := []map[string]any{
			{
				"relationship_type": string(edgetype.InZone), "source_uid": wafUID1, "target_uid": zoneUID,
				"provider": "cloudflare", "account_id": "cf-12491", "resolution_mode": "zone_id",
			},
			{
				"relationship_type": string(edgetype.InZone), "source_uid": wafUID1, "target_uid": absentZone,
				"provider": "cloudflare", "account_id": "cf-12491", "resolution_mode": "zone_id",
			},
		}
		for attempt := 0; attempt < 2; attempt++ {
			if err := writer.WriteCloudflareNodeProperties(ctx, wafProps, wafScope1, "gen-1", EvidenceSource); err != nil {
				t.Fatalf("WriteCloudflareNodeProperties(waf gen-1 #%d): %v", attempt, err)
			}
			if err := writer.WriteCloudflareEdges(ctx, wafEdges1, wafScope1, "gen-1", EvidenceSource); err != nil {
				t.Fatalf("WriteCloudflareEdges(waf gen-1 #%d): %v", attempt, err)
			}
		}
		if err := writer.WriteCloudflareEdges(ctx, []map[string]any{{
			"relationship_type": string(edgetype.InZone), "source_uid": wafUID2, "target_uid": zoneUID,
			"provider": "cloudflare", "account_id": "cf-12491", "resolution_mode": "zone_id",
		}}, wafScope2, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareEdges(waf scope2): %v", err)
		}

		// Verify stamped properties, absent zone non-fabrication, and idempotent IN_ZONE count.
		readback, err := runner.Query(ctx, `
MATCH (w:CloudResource {uid: $waf1})
OPTIONAL MATCH (w)-[r1:IN_ZONE {scope_id: $s1}]->(z:CloudResource {uid: $zone})
OPTIONAL MATCH (abs:CloudResource {uid: $absent})
RETURN w.zone_name AS zone_name, w.phase AS phase, w.rule_count AS rule_count,
       w.rule_summaries_truncated AS truncated, count(DISTINCT r1) AS in_zone_cnt, count(DISTINCT abs) AS absent_cnt`,
			map[string]any{"waf1": wafUID1, "zone": zoneUID, "s1": wafScope1, "absent": absentZone})
		if err != nil {
			t.Fatalf("readback WAF state: %v", err)
		}
		rb := readback[0]
		if rb["zone_name"] != "example.com" || rb["phase"] != "http_request_firewall_managed" ||
			rb["rule_count"].(int64) != 2 || rb["truncated"] != true ||
			rb["in_zone_cnt"].(int64) != 1 || rb["absent_cnt"].(int64) != 0 {
			t.Fatalf("unexpected WAF readback: %+v", rb)
		}

		// Superseding generation clears absent metadata and RetractStaleCloudflareEdges drops stale gen-1 IN_ZONE
		// while preserving wafScope2 IN_ZONE and DNSRecord-[:IN_ZONE]->DNSZone.
		if err := writer.WriteCloudflareNodeProperties(ctx, []map[string]any{{
			"uid": wafUID1, "provider": "cloudflare",
			"zone_id": "", "zone_name": "", "zone_uid": "", "phase": "http_ratelimit", "ruleset_kind": "root",
			"rule_count": nil, "enabled_rule_count": nil, "managed_ruleset_refs": []string{},
			"action_counts_json": "", "rule_summaries_json": "", "rule_summaries_truncated": false,
		}}, wafScope1, "gen-2", EvidenceSource); err != nil {
			t.Fatalf("WriteCloudflareNodeProperties(waf gen-2 clear): %v", err)
		}
		if err := writer.RetractStaleCloudflareEdges(ctx, wafScope1, "gen-2", EvidenceSource); err != nil {
			t.Fatalf("RetractStaleCloudflareEdges(wafScope1 gen-2): %v", err)
		}

		// Same-generation RetractCloudflareEdges on wafScope1 also leaves wafScope2 and DNS IN_ZONE intact.
		if err := writer.RetractCloudflareEdges(ctx, []string{wafScope1}, "gen-2", EvidenceSource); err != nil {
			t.Fatalf("RetractCloudflareEdges(wafScope1): %v", err)
		}

		afterRows, err := runner.Query(ctx, `
MATCH (w1:CloudResource {uid: $waf1})
OPTIONAL MATCH (w1)-[r1:IN_ZONE]->(:CloudResource)
OPTIONAL MATCH (:CloudResource {uid: $waf2})-[r2:IN_ZONE {scope_id: $s2}]->(:CloudResource {uid: $zone})
OPTIONAL MATCH (:DNSRecord {id: $rid})-[rdns:IN_ZONE]->(:DNSZone {id: $zid})
RETURN w1.zone_name AS zone_name, w1.rule_count AS rule_count, w1.rule_summaries_truncated AS truncated,
       count(DISTINCT r1) AS s1_in_zone, count(DISTINCT r2) AS s2_in_zone, count(DISTINCT rdns) AS dns_in_zone`,
			map[string]any{"waf1": wafUID1, "waf2": wafUID2, "zone": zoneUID, "s2": wafScope2, "rid": dnsRecUID, "zid": dnsZoneUID})
		if err != nil {
			t.Fatalf("readback post-retract WAF state: %v", err)
		}
		ar := afterRows[0]
		if ar["zone_name"] != "" || ar["rule_count"] != nil || ar["truncated"] != false ||
			ar["s1_in_zone"].(int64) != 0 || ar["s2_in_zone"].(int64) != 1 || ar["dns_in_zone"].(int64) != 1 {
			t.Fatalf("unexpected post-retract WAF/DNS isolation state: %+v", ar)
		}
	})
}
