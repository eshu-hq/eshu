// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package dns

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
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type dnsBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openDNSBoltRunner(t *testing.T) *dnsBoltRunner {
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
	runner := &dnsBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *dnsBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *dnsBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *dnsBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *dnsBoltRunner) runCypher(ctx context.Context, cypher string, params map[string]any) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: cypher, Parameters: params})
}

func (r *dnsBoltRunner) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

func (r *dnsBoltRunner) ProfilePlan(ctx context.Context, accessMode neo4jdriver.AccessMode, cypher string, params map[string]any) ([]string, int64, error) {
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

func TestCloudDNSWriterLiveProjectionRetractionAndProfile(t *testing.T) {
	ctx := context.Background()
	runner := openDNSBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		awsScope   = "aws:122240001:us-east-1:route53"
		gcpScope   = "gcp:122240001:global:dns"
		otherScope = "aws:122249999:us-east-1:route53"
		zoneAWSUID = "aws:122240001:global:aws_route53_hosted_zone:Z12224LIVE"
		zoneGCPUID = "gcp:122240001:global:dns.googleapis.com/ManagedZone:mz12224"
		albUID     = "aws:122240001:us-east-1:aws_elbv2_load_balancer:alb12224"
		otherZone  = "aws:122249999:global:aws_route53_hosted_zone:Z12224OTHER"
		uidExact   = "dns:aws:122240001:Z12224LIVE:api.live.example.com:A:"
		uidMissing = "dns:aws:122240001:Z12224LIVE:missing.live.example.com:CNAME:"
		uidRetract = "dns:aws:122240001:Z12224LIVE:gone.live.example.com:TXT:"
		uidGCPFP   = "dns:gcp:122240001:mz12224:fp-hash-1:A:"
		uidOther   = "dns:aws:122249999:Z12224OTHER:keep.other.example.com:A:"
		missingCR  = "aws:122240001:us-east-1:aws_elbv2_load_balancer:does-not-exist"
	)

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (n:DNSRecord) WHERE n.scope_id IN $scopes DETACH DELETE n`,
			map[string]any{"scopes": []string{awsScope, gcpScope, otherScope}})
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{zoneAWSUID, zoneGCPUID, albUID, otherZone, missingCR}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{zoneAWSUID, zoneGCPUID, albUID, otherZone}},
	); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	writer := NewWriter(runner, 100)

	// Generation 1: positive exact IN_ZONE + ROUTES_TO, missing CloudResource target (never fabricated), fingerprinted GCP record, and sibling scope.
	gen1Nodes := []map[string]any{
		{
			"uid": uidExact, "provider": "aws", "account_id": "122240001", "region": "us-east-1",
			"hosted_zone_id": "Z12224LIVE", "hosted_zone_name": "live.example.com.",
			"record_name": "api.live.example.com.", "normalized_record_name": "api.live.example.com",
			"record_type": "A", "ttl": int64(300), "targets": []string{"dualstack.alb12224.us-east-1.elb.amazonaws.com"},
			"alias_target_dns_name": "dualstack.alb12224.us-east-1.elb.amazonaws.com.", "alias_target_hosted_zone_id": "ZALB",
			"target_cloud_resource_uid": albUID, "zone_cloud_resource_uid": zoneAWSUID,
			"is_fingerprinted": false, "owning_repo_id": "repo-live",
		},
		{
			"uid": uidMissing, "provider": "aws", "account_id": "122240001", "region": "us-east-1",
			"hosted_zone_id": "Z12224LIVE", "hosted_zone_name": "live.example.com.",
			"record_name": "missing.live.example.com.", "normalized_record_name": "missing.live.example.com",
			"record_type": "CNAME", "ttl": int64(60), "targets": []string{"does-not-exist.elb.amazonaws.com"},
			"alias_target_dns_name": "", "alias_target_hosted_zone_id": "",
			"target_cloud_resource_uid": "", "zone_cloud_resource_uid": zoneAWSUID,
			"is_fingerprinted": false, "owning_repo_id": "",
		},
		{
			"uid": uidRetract, "provider": "aws", "account_id": "122240001", "region": "us-east-1",
			"hosted_zone_id": "Z12224LIVE", "hosted_zone_name": "live.example.com.",
			"record_name": "gone.live.example.com.", "normalized_record_name": "gone.live.example.com",
			"record_type": "TXT", "ttl": int64(300), "targets": []string{"v=spf1"},
			"alias_target_dns_name": "", "alias_target_hosted_zone_id": "",
			"target_cloud_resource_uid": "", "zone_cloud_resource_uid": zoneAWSUID,
			"is_fingerprinted": false, "owning_repo_id": "",
		},
	}
	gen1Edges := []map[string]any{
		{"relationship_type": string(edgetype.InZone), "source_uid": uidExact, "target_uid": zoneAWSUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "hosted_zone_id"},
		{"relationship_type": string(edgetype.RoutesTo), "source_uid": uidExact, "target_uid": albUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "alias_dns_name"},
		{"relationship_type": string(edgetype.InZone), "source_uid": uidMissing, "target_uid": zoneAWSUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "hosted_zone_id"},
		{"relationship_type": string(edgetype.RoutesTo), "source_uid": uidMissing, "target_uid": missingCR, "provider": "aws", "account_id": "122240001", "resolution_mode": "target_dns_name"},
		{"relationship_type": string(edgetype.InZone), "source_uid": uidRetract, "target_uid": zoneAWSUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "hosted_zone_id"},
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := writer.WriteDNSRecordNodes(ctx, gen1Nodes, awsScope, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("WriteDNSRecordNodes(gen-1 attempt %d): %v", attempt, err)
		}
		if err := writer.WriteDNSRecordEdges(ctx, gen1Edges, awsScope, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("WriteDNSRecordEdges(gen-1 attempt %d): %v", attempt, err)
		}
	}

	// Write GCP fingerprinted record (IN_ZONE only) + unrelated sibling scope.
	if err := writer.WriteDNSRecordNodes(ctx, []map[string]any{{
		"uid": uidGCPFP, "provider": "gcp", "account_id": "122240001", "region": "global",
		"hosted_zone_id": "mz12224", "hosted_zone_name": "fp-zone", "record_name": "fp-hash-1",
		"normalized_record_name": "fp-hash-1", "record_type": "A", "ttl": int64(300),
		"targets": []string{"fp-target"}, "alias_target_dns_name": "", "alias_target_hosted_zone_id": "",
		"target_cloud_resource_uid": "", "zone_cloud_resource_uid": zoneGCPUID, "is_fingerprinted": true, "owning_repo_id": "",
	}}, gcpScope, "gen-gcp-1", EvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordNodes(gcp): %v", err)
	}
	if err := writer.WriteDNSRecordEdges(ctx, []map[string]any{{
		"relationship_type": string(edgetype.InZone), "source_uid": uidGCPFP, "target_uid": zoneGCPUID,
		"provider": "gcp", "account_id": "122240001", "resolution_mode": "managed_zone_full_resource_name",
	}}, gcpScope, "gen-gcp-1", EvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordEdges(gcp): %v", err)
	}
	if err := writer.WriteDNSRecordNodes(ctx, []map[string]any{{
		"uid": uidOther, "provider": "aws", "account_id": "122249999", "region": "us-east-1",
		"hosted_zone_id": "Z12224OTHER", "hosted_zone_name": "other.example.com.", "record_name": "keep.other.example.com.",
		"normalized_record_name": "keep.other.example.com", "record_type": "A", "ttl": int64(60),
		"targets": []string{"1.2.3.4"}, "alias_target_dns_name": "", "alias_target_hosted_zone_id": "",
		"target_cloud_resource_uid": "", "zone_cloud_resource_uid": otherZone, "is_fingerprinted": false, "owning_repo_id": "",
	}}, otherScope, "gen-other-1", EvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordNodes(other): %v", err)
	}

	// Assert missing :CloudResource was NEVER fabricated by MATCH-MATCH-MERGE.
	missingRows, err := runner.Query(ctx, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": missingCR})
	if err != nil || missingRows[0]["cnt"].(int64) != 0 {
		t.Fatalf("fabricated missing CloudResource count=%v err=%v", missingRows, err)
	}

	// Verify PROFILE of canonical retract & node/edge statements uses index seeks (zero full label scans).
	retractNodeOps, retractNodeHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractStaleDNSRecordNodesCypher, map[string]any{"scope_id": awsScope, "generation_id": "gen-1", "evidence_source": EvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE RetractStaleDNSRecordNodesCypher: %v", err)
	}
	retractEdgeOps, retractEdgeHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractStaleDNSRecordEdgesCypher, map[string]any{"scope_id": awsScope, "generation_id": "gen-1", "evidence_source": EvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE RetractStaleDNSRecordEdgesCypher: %v", err)
	}
	byUIDOps, byUIDHits, err := runner.ProfilePlan(ctx, neo4jdriver.AccessModeWrite,
		RetractDNSRecordEdgesByUIDsCypher, map[string]any{"uids": []string{uidExact}, "scope_ids": []string{awsScope}, "evidence_source": EvidenceSource})
	if err != nil {
		t.Fatalf("PROFILE RetractDNSRecordEdgesByUIDsCypher: %v", err)
	}
	t.Logf("Neo4j PROFILE RetractStaleNodes hits=%d ops=%s", retractNodeHits, strings.Join(retractNodeOps, " -> "))
	t.Logf("Neo4j PROFILE RetractStaleEdges hits=%d ops=%s", retractEdgeHits, strings.Join(retractEdgeOps, " -> "))
	t.Logf("Neo4j PROFILE RetractByUIDs hits=%d ops=%s", byUIDHits, strings.Join(byUIDOps, " -> "))
	for name, ops := range map[string][]string{
		"RetractStaleNodes": retractNodeOps,
		"RetractStaleEdges": retractEdgeOps,
	} {
		joined := strings.Join(ops, " ")
		if !strings.Contains(joined, "NodeIndexSeek") && !strings.Contains(joined, "NodeUniqueIndexSeek") {
			t.Errorf("%s PROFILE missing index seek: %s", name, joined)
		}
		if strings.Contains(joined, "AllNodesScan") || strings.Contains(joined, "NodeByLabelScan") {
			t.Errorf("%s PROFILE performed full scan: %s", name, joined)
		}
	}
	if byUIDJoined := strings.Join(byUIDOps, " "); !strings.Contains(byUIDJoined, "NodeUniqueIndexSeek") {
		t.Errorf("RetractByUIDs PROFILE missing NodeUniqueIndexSeek: %s", byUIDJoined)
	}

	// Generation 2: uidExact loses ROUTES_TO target (ambiguous or removed), uidRetract disappears completely.
	gen2Nodes := []map[string]any{gen1Nodes[0], gen1Nodes[1]}
	gen2Nodes[0]["target_cloud_resource_uid"] = ""
	gen2Edges := []map[string]any{
		{"relationship_type": string(edgetype.InZone), "source_uid": uidExact, "target_uid": zoneAWSUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "hosted_zone_id"},
		{"relationship_type": string(edgetype.InZone), "source_uid": uidMissing, "target_uid": zoneAWSUID, "provider": "aws", "account_id": "122240001", "resolution_mode": "hosted_zone_id"},
	}
	if err := writer.WriteDNSRecordNodes(ctx, gen2Nodes, awsScope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordNodes(gen-2): %v", err)
	}
	if err := writer.WriteDNSRecordEdges(ctx, gen2Edges, awsScope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordEdges(gen-2): %v", err)
	}
	if err := writer.RetractStaleDNSRecordEdges(ctx, awsScope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleDNSRecordEdges(gen-2): %v", err)
	}
	if err := writer.RetractStaleDNSRecordNodes(ctx, awsScope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleDNSRecordNodes(gen-2): %v", err)
	}

	// Verify: uidExact has IN_ZONE=1, ROUTES_TO=0; uidRetract deleted; gcp and sibling scope untouched!
	checkRows, err := runner.Query(ctx, `
OPTIONAL MATCH (gone:DNSRecord {uid: $gone})
OPTIONAL MATCH (exact:DNSRecord {uid: $exact})-[rz:IN_ZONE]->()
OPTIONAL MATCH (exact)-[rr:ROUTES_TO]->()
OPTIONAL MATCH (other:DNSRecord {uid: $other})
OPTIONAL MATCH (gcp:DNSRecord {uid: $gcp})-[rgz:IN_ZONE]->()
RETURN count(DISTINCT gone) AS gone_cnt,
       count(DISTINCT rz) AS exact_in_zone,
       count(DISTINCT rr) AS exact_routes_to,
       count(DISTINCT other) AS other_cnt,
       count(DISTINCT rgz) AS gcp_in_zone`,
		map[string]any{"gone": uidRetract, "exact": uidExact, "other": uidOther, "gcp": uidGCPFP})
	if err != nil {
		t.Fatalf("verify gen-2 graph state: %v", err)
	}
	row := checkRows[0]
	if row["gone_cnt"].(int64) != 0 || row["exact_in_zone"].(int64) != 1 || row["exact_routes_to"].(int64) != 0 ||
		row["other_cnt"].(int64) != 1 || row["gcp_in_zone"].(int64) != 1 {
		t.Fatalf("unexpected post-retract graph state: %+v", row)
	}
}
