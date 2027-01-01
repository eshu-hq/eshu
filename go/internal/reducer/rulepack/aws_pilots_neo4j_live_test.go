// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package rulepack_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

type liveRulePackBoltExecutor struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openLiveRulePackBoltExecutor(t *testing.T) *liveRulePackBoltExecutor {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN or ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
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
	username := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME"))
	if username == "" {
		username = strings.TrimSpace(os.Getenv("NEO4J_USERNAME"))
	}
	if username != "" {
		password := os.Getenv("ESHU_NEO4J_PASSWORD")
		if password == "" {
			password = os.Getenv("NEO4J_PASSWORD")
		}
		authToken = neo4jdriver.BasicAuth(username, password, "")
	}

	driver, err := neo4jdriver.NewDriverWithContext(dsn, authToken)
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return &liveRulePackBoltExecutor{driver: driver, database: database}
}

func (e *liveRulePackBoltExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (e *liveRulePackBoltExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.database,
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

func (e *liveRulePackBoltExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	counts, err := e.ExecuteCountedWriteGroup(ctx, []sourcecypher.Statement{stmt})
	if err != nil {
		return 0, err
	}
	return counts[0], nil
}

func (e *liveRulePackBoltExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.database,
	})
	defer func() { _ = session.Close(ctx) }()
	counts := make([]int64, len(stmts))
	for i, stmt := range stmts {
		val, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
			res, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if err != nil {
				return int64(0), err
			}
			rec, err := res.Single(ctx)
			if err != nil {
				return int64(0), err
			}
			raw, ok := rec.Get(sourcecypher.MatchedCountColumn)
			if !ok {
				return int64(0), fmt.Errorf("missing %s column", sourcecypher.MatchedCountColumn)
			}
			n, ok := raw.(int64)
			if !ok {
				return int64(0), fmt.Errorf("%s column is %T, want int64", sourcecypher.MatchedCountColumn, raw)
			}
			return n, nil
		})
		if err != nil {
			return nil, err
		}
		counts[i] = val.(int64)
	}
	return counts, nil
}

func (e *liveRulePackBoltExecutor) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: e.database,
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
	out := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.AsMap())
	}
	return out, nil
}

func (e *liveRulePackBoltExecutor) seedCloudResources(ctx context.Context, t *testing.T, nodes []map[string]any) {
	t.Helper()
	err := e.Execute(ctx, sourcecypher.Statement{
		Cypher: `UNWIND $rows AS row
MERGE (n:CloudResource {uid: row.uid})
SET n.id = row.uid,
    n.name = row.name,
    n.scope_id = row.scope_id,
    n.evidence_source = row.evidence_source,
    n.test_nonce = row.test_nonce`,
		Parameters: map[string]any{"rows": nodes},
	})
	if err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}
}

func envFactScoped(scopeID, genID, id, kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:           id,
		FactKind:         kind,
		ScopeID:          scopeID,
		GenerationID:     genID,
		SourceConfidence: facts.SourceConfidenceObserved,
		Payload:          payload,
	}
}

func newLiveHandler(cp rulepack.CompiledPack, exec *liveRulePackBoltExecutor, envs []facts.Envelope) rulepack.Handler {
	admit := &recordingGraphWriters{}
	return rulepack.Handler{
		Pack:            cp,
		Reader:          &recordingReader{envs: envs},
		Nodes:           generic.NewGenericNodeWriterWithDialect(exec, 500, search.On),
		Edges:           generic.NewGenericEdgeWriter(exec, 500),
		Properties:      generic.NewGenericNodePropertyWriterWithDialect(exec, 500, search.On),
		AdmissionWriter: admit,
		ReadinessLookup: allReadyLookup,
	}
}

func TestBundledAWSPilotsLiveNeo4j(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx := context.Background()
	nonce := fmt.Sprintf("rp-aws-live-%d", time.Now().UnixNano())

	t.Cleanup(func() {
		_ = exec.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (n:CloudResource {test_nonce: $nonce}) DETACH DELETE n`,
			Parameters: map[string]any{"nonce": nonce},
		})
		_ = exec.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     `MATCH (p:ExternalPrincipal) WHERE NOT EXISTS { (p)--() } AND p.rule_pack = 's3_external_principal_grant' DELETE p`,
			Parameters: map[string]any{},
		})
	})

	t.Run("s3_external_principal_grant_two_scope_shared_node_and_bool_types", func(t *testing.T) {
		cp := loadBundledPack(t, reducercontract.DomainS3ExternalPrincipalGrantMaterialization)
		scopeA := nonce + "-scope-a"
		scopeB := nonce + "-scope-b"
		acctA := "111100001111"
		acctB := "222200002222"
		bucketAName := nonce + "-bucket-a"
		bucketBName := nonce + "-bucket-b"
		bucketAARN := "arn:aws:s3:::" + bucketAName
		bucketBARN := "arn:aws:s3:::" + bucketBName
		bucketAUID := cloudUID(acctA, "us-east-1", "aws_s3_bucket", bucketAARN)
		bucketBUID := cloudUID(acctB, "us-east-1", "aws_s3_bucket", bucketBARN)
		pubUID := extPrincipalUID("public", "*")
		soloAccount := "999988887777"
		soloUID := extPrincipalUID("aws_account", soloAccount)

		exec.seedCloudResources(ctx, t, []map[string]any{
			{"uid": bucketAUID, "name": bucketAName, "scope_id": scopeA, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": bucketBUID, "name": bucketBName, "scope_id": scopeB, "evidence_source": "collector/aws", "test_nonce": nonce},
		})

		envsB := []facts.Envelope{
			envFactScoped(scopeB, "gen-1", "b-res", "aws_resource", map[string]any{
				"account_id": acctB, "region": "us-east-1",
				"resource_type": "aws_s3_bucket", "resource_id": bucketBARN, "arn": bucketBARN, "name": bucketBName,
			}),
			envFactScoped(scopeB, "gen-1", "b-grant-pub", "s3_external_principal_grant", map[string]any{
				"bucket_name": bucketBName, "principal_kind": "public", "principal_value": "*",
				"grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false,
			}),
		}
		envsA := []facts.Envelope{
			envFactScoped(scopeA, "gen-1", "a-res", "aws_resource", map[string]any{
				"account_id": acctA, "region": "us-east-1",
				"resource_type": "aws_s3_bucket", "resource_id": bucketAARN, "arn": bucketAARN, "name": bucketAName,
			}),
			envFactScoped(scopeA, "gen-1", "a-grant-pub", "s3_external_principal_grant", map[string]any{
				"bucket_name": bucketAName, "principal_kind": "public", "principal_value": "*",
				"grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false,
			}),
			envFactScoped(scopeA, "gen-1", "a-grant-solo", "s3_external_principal_grant", map[string]any{
				"bucket_name": bucketAName, "principal_kind": "aws_account", "principal_value": soloAccount,
				"principal_account_id": soloAccount, "principal_partition": "aws",
				"grant_outcome": "cross_account", "is_public": false, "is_cross_account": true, "is_service_principal": false,
			}),
		}

		// Scope B writes public:* first, then Scope A writes public:* (overwriting n.scope_id to scopeA) + soloAccount.
		if _, err := newLiveHandler(cp, exec, envsB).Handle(ctx, reducercontract.Intent{
			IntentID: "live-grant-b-1", ScopeID: scopeB, GenerationID: "gen-1",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeB}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Scope B write: %v", err)
		}
		if _, err := newLiveHandler(cp, exec, envsA).Handle(ctx, reducercontract.Intent{
			IntentID: "live-grant-a-1", ScopeID: scopeA, GenerationID: "gen-1",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeA}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Scope A write: %v", err)
		}

		// Verify native Neo4j boolean property predicates and readback types.
		rows, err := exec.Query(ctx, `
MATCH (s:CloudResource {uid: $bucketA})-[r:GRANTS_ACCESS_TO]->(p:ExternalPrincipal {uid: $pubUID})
WHERE r.is_public = true AND r.is_cross_account = false AND r.is_service_principal = false
RETURN r.is_public AS is_public, r.is_cross_account AS is_cross_account,
       r.is_service_principal AS is_service_principal, p.scope_id AS node_scope`,
			map[string]any{"bucketA": bucketAUID, "pubUID": pubUID})
		if err != nil {
			t.Fatalf("query native bool grant: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("native bool WHERE matched %d rows, want 1", len(rows))
		}
		if v, ok := rows[0]["is_public"].(bool); !ok || !v {
			t.Fatalf("r.is_public = %#v (%T), want bool(true)", rows[0]["is_public"], rows[0]["is_public"])
		}
		if v, ok := rows[0]["is_cross_account"].(bool); !ok || v {
			t.Fatalf("r.is_cross_account = %#v (%T), want bool(false)", rows[0]["is_cross_account"], rows[0]["is_cross_account"])
		}
		if v, ok := rows[0]["is_service_principal"].(bool); !ok || v {
			t.Fatalf("r.is_service_principal = %#v (%T), want bool(false)", rows[0]["is_service_principal"], rows[0]["is_service_principal"])
		}
		if rows[0]["node_scope"] != scopeA {
			t.Fatalf("shared ExternalPrincipal scope_id = %v, want %s (precondition for P1-1)", rows[0]["node_scope"], scopeA)
		}

		// Now Scope A retracts (gen-2 has no active grants).
		if _, err := newLiveHandler(cp, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-grant-a-2", ScopeID: scopeA, GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeA}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Scope A retract: %v", err)
		}

		// Scope A's edges must be gone.
		rowsA, err := exec.Query(ctx, `MATCH (s:CloudResource {uid: $bucketA})-[r:GRANTS_ACCESS_TO]->(:ExternalPrincipal) RETURN count(r) AS c`,
			map[string]any{"bucketA": bucketAUID})
		if err != nil {
			t.Fatalf("query scope A edges after retract: %v", err)
		}
		if rowsA[0]["c"].(int64) != 0 {
			t.Fatalf("Scope A GRANTS_ACCESS_TO count = %v, want 0", rowsA[0]["c"])
		}

		// Scope A's unshared solo ExternalPrincipal must have been deleted as an orphan.
		rowsSolo, err := exec.Query(ctx, `MATCH (p:ExternalPrincipal {uid: $soloUID}) RETURN count(p) AS c`,
			map[string]any{"soloUID": soloUID})
		if err != nil {
			t.Fatalf("query solo ExternalPrincipal after retract: %v", err)
		}
		if rowsSolo[0]["c"].(int64) != 0 {
			t.Fatalf("unshared solo ExternalPrincipal count = %v, want 0", rowsSolo[0]["c"])
		}

		// CRITICAL P1-1: Scope B's GRANTS_ACCESS_TO edge and shared public:* ExternalPrincipal MUST survive!
		rowsB, err := exec.Query(ctx, `
MATCH (s:CloudResource {uid: $bucketB})-[r:GRANTS_ACCESS_TO]->(p:ExternalPrincipal {uid: $pubUID})
WHERE r.scope_id = $scopeB AND r.is_public = true
RETURN count(r) AS c`,
			map[string]any{"bucketB": bucketBUID, "pubUID": pubUID, "scopeB": scopeB})
		if err != nil {
			t.Fatalf("query scope B edge after scope A retract: %v", err)
		}
		if rowsB[0]["c"].(int64) != 1 {
			t.Fatalf("Scope B GRANTS_ACCESS_TO edge count = %v, want 1 (shared ExternalPrincipal DETACH DELETE regression!)", rowsB[0]["c"])
		}

		// Retract Scope B as well so cleanup is complete.
		if _, err := newLiveHandler(cp, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-grant-b-2", ScopeID: scopeB, GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeB}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Scope B retract: %v", err)
		}
		rowsBAfter, err := exec.Query(ctx, `MATCH (s:CloudResource {uid: $bucketB})-[r:GRANTS_ACCESS_TO]->(:ExternalPrincipal) RETURN count(r) AS c`,
			map[string]any{"bucketB": bucketBUID})
		if err != nil {
			t.Fatalf("query scope B edges after scope B retract: %v", err)
		}
		if rowsBAfter[0]["c"].(int64) != 0 {
			t.Fatalf("Scope B GRANTS_ACCESS_TO count after retract = %v, want 0", rowsBAfter[0]["c"])
		}
	})

	t.Run("s3_logs_to_phase1_and_phase2_write_and_retract", func(t *testing.T) {
		cp := loadBundledPack(t, reducercontract.DomainS3LogsToMaterialization)
		scope1 := nonce + "-logs-1"
		scopeSib := nonce + "-logs-sib"
		acct := "333300003333"
		appName := nonce + "-app"
		logName := nonce + "-central-logs"
		appARN := "arn:aws:s3:::" + appName
		logARN := "arn:aws:s3:::" + logName
		cwName := "/aws/waf/" + nonce
		cwARN := "arn:aws:logs:us-east-1:" + acct + ":log-group:" + cwName + ":*"
		vpcID := "vpc-" + nonce
		albID := "alb-" + nonce
		wafID := "waf-" + nonce
		trailID := "trail-" + nonce
		trailARN := "arn:aws:cloudtrail:us-east-1:" + acct + ":trail/" + trailID

		appUID := cloudUID(acct, "us-east-1", "aws_s3_bucket", appARN)
		logUID := cloudUID(acct, "us-east-1", "aws_s3_bucket", logARN)
		cwUID := cloudUID(acct, "us-east-1", "aws_cloudwatch_logs_log_group", cwName)
		vpcUID := cloudUID(acct, "us-east-1", "aws_ec2_vpc", vpcID)
		albUID := cloudUID(acct, "us-east-1", "aws_elbv2_load_balancer", albID)
		wafUID := cloudUID(acct, "us-east-1", "aws_wafv2_web_acl", wafID)
		trailUID := cloudUID(acct, "us-east-1", "aws_cloudtrail_trail", trailID)

		exec.seedCloudResources(ctx, t, []map[string]any{
			{"uid": appUID, "name": appName, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": logUID, "name": logName, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": cwUID, "name": cwName, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": vpcUID, "name": vpcID, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": albUID, "name": albID, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": wafUID, "name": wafID, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": trailUID, "name": trailID, "scope_id": scope1, "evidence_source": "collector/aws", "test_nonce": nonce},
		})

		// Seed a sibling scope LOGS_TO edge that must survive scope1 retraction.
		sibBucketName := nonce + "-sib-app"
		sibBucketARN := "arn:aws:s3:::" + sibBucketName
		sibBucketUID := cloudUID(acct, "us-east-1", "aws_s3_bucket", sibBucketARN)
		exec.seedCloudResources(ctx, t, []map[string]any{
			{"uid": sibBucketUID, "name": sibBucketName, "scope_id": scopeSib, "evidence_source": "collector/aws", "test_nonce": nonce},
		})
		envsSib := []facts.Envelope{
			envFactScoped(scopeSib, "gen-1", "sib-src", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_s3_bucket",
				"resource_id": sibBucketARN, "arn": sibBucketARN, "name": sibBucketName,
			}),
			envFactScoped(scopeSib, "gen-1", "sib-dst", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_s3_bucket",
				"resource_id": logARN, "arn": logARN, "name": logName,
			}),
			envFactScoped(scopeSib, "gen-1", "sib-posture", "s3_bucket_posture", map[string]any{
				"account_id": acct, "region": "us-east-1", "bucket_name": sibBucketName, "logging_target_bucket": logName,
			}),
		}
		if _, err := newLiveHandler(cp, exec, envsSib).Handle(ctx, reducercontract.Intent{
			IntentID: "live-logs-sib", ScopeID: scopeSib, GenerationID: "gen-1",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeSib}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("sibling logs_to write: %v", err)
		}

		// Gen-1: Phase 1 S3 + Phase 2 ELBv2 + WAFv2 + VPC Flow Logs + CloudTrail (direct S3 + rel CW).
		envsGen1 := []facts.Envelope{
			envFactScoped(scope1, "gen-1", "r-app", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_s3_bucket",
				"resource_id": appARN, "arn": appARN, "name": appName,
			}),
			envFactScoped(scope1, "gen-1", "r-log", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_s3_bucket",
				"resource_id": logARN, "arn": logARN, "name": logName,
			}),
			envFactScoped(scope1, "gen-1", "r-cw", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_cloudwatch_logs_log_group",
				"resource_id": cwName, "arn": cwARN, "name": cwName,
			}),
			envFactScoped(scope1, "gen-1", "r-vpc", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_ec2_vpc", "resource_id": vpcID,
			}),
			envFactScoped(scope1, "gen-1", "p-s3", "s3_bucket_posture", map[string]any{
				"account_id": acct, "region": "us-east-1", "bucket_name": appName, "logging_target_bucket": logName,
			}),
			envFactScoped(scope1, "gen-1", "r-alb", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_elbv2_load_balancer", "resource_id": albID,
				"attributes": map[string]any{"type": "application", "access_logs_s3_enabled": true, "access_logs_s3_bucket": logName},
			}),
			envFactScoped(scope1, "gen-1", "r-waf", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_wafv2_web_acl", "resource_id": wafID,
				"attributes": map[string]any{"logging_enabled": true, "log_destination_arns": []any{logARN}},
			}),
			envFactScoped(scope1, "gen-1", "r-flow", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_vpc_flow_log", "resource_id": "fl-" + nonce,
				"attributes": map[string]any{"flow_log_status": "ACTIVE", "resource_id": vpcID, "log_group_name": cwName},
			}),
			envFactScoped(scope1, "gen-1", "r-ct", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_cloudtrail_trail",
				"resource_id": trailID, "arn": trailARN,
				"attributes": map[string]any{"is_logging": true, "s3_bucket_name": logName},
			}),
			envFactScoped(scope1, "gen-1", "rel-ct-cw", "aws_relationship", map[string]any{
				"account_id": acct, "region": "us-east-1", "relationship_type": "cloudtrail_trail_logs_to_cloudwatch_logs",
				"source_arn": trailARN, "target_arn": cwARN,
			}),
		}
		if _, err := newLiveHandler(cp, exec, envsGen1).Handle(ctx, reducercontract.Intent{
			IntentID: "live-logs-1", ScopeID: scope1, GenerationID: "gen-1",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scope1}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("logs_to gen-1 write: %v", err)
		}

		// Expect 6 LOGS_TO edges in scope1.
		rows, err := exec.Query(ctx, `
MATCH (s:CloudResource)-[r:LOGS_TO]->(t:CloudResource)
WHERE r.scope_id = $scope1
RETURN s.uid AS src, t.uid AS dst, r.log_source_type AS lst, r.resolution_mode AS mode`,
			map[string]any{"scope1": scope1})
		if err != nil {
			t.Fatalf("query scope1 LOGS_TO: %v", err)
		}
		if len(rows) != 6 {
			t.Fatalf("scope1 gen-1 LOGS_TO count = %d, want 6: %+v", len(rows), rows)
		}

		// Gen-2 retracts scope1 (empty facts) -> all 6 scope1 edges gone, sibling scope edge preserved.
		if _, err := newLiveHandler(cp, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-logs-2", ScopeID: scope1, GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:" + scope1}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("logs_to gen-2 retract: %v", err)
		}
		rowsAfter, err := exec.Query(ctx, `MATCH ()-[r:LOGS_TO]->() WHERE r.scope_id = $scope1 RETURN count(r) AS c`,
			map[string]any{"scope1": scope1})
		if err != nil {
			t.Fatalf("query scope1 after retract: %v", err)
		}
		if rowsAfter[0]["c"].(int64) != 0 {
			t.Fatalf("scope1 LOGS_TO count after retract = %v, want 0", rowsAfter[0]["c"])
		}
		rowsSib, err := exec.Query(ctx, `MATCH (s:CloudResource {uid: $sib})-[r:LOGS_TO]->(t:CloudResource {uid: $dst}) WHERE r.scope_id = $scopeSib RETURN count(r) AS c`,
			map[string]any{"sib": sibBucketUID, "dst": logUID, "scopeSib": scopeSib})
		if err != nil {
			t.Fatalf("query sibling LOGS_TO: %v", err)
		}
		if rowsSib[0]["c"].(int64) != 1 {
			t.Fatalf("sibling LOGS_TO count = %v, want 1", rowsSib[0]["c"])
		}
	})

	t.Run("ec2_block_device_kms_posture_typed_write_and_prefix_only_retract", func(t *testing.T) {
		cp := loadBundledPack(t, reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization)
		scopeID := nonce + "-kms"
		acct := "444400004444"
		instID := "i-" + nonce
		volID := "vol-" + nonce
		keyARN := "arn:aws:kms:us-east-1:" + acct + ":key/cmk-" + nonce
		instUID := cloudUID(acct, "us-east-1", "aws_ec2_instance", instID)

		exec.seedCloudResources(ctx, t, []map[string]any{
			{"uid": instUID, "name": "web-01", "scope_id": "inventory-primary", "evidence_source": "collector/aws", "test_nonce": nonce},
		})

		envs := []facts.Envelope{
			envFactScoped(scopeID, "gen-1", "k-cmk", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_kms_key",
				"resource_id": "cmk-" + nonce, "arn": keyARN, "attributes": map[string]any{"key_manager": "CUSTOMER"},
			}),
			envFactScoped(scopeID, "gen-1", "v-1", "aws_resource", map[string]any{
				"account_id": acct, "region": "us-east-1", "resource_type": "aws_ec2_volume",
				"resource_id": volID, "arn": "arn:aws:ec2:us-east-1:" + acct + ":volume/" + volID,
				"attributes": map[string]any{"encrypted": true, "attachments": []any{map[string]any{"instance_id": instID, "state": "attached"}}},
			}),
			envFactScoped(scopeID, "gen-1", "rel-1", "aws_relationship", map[string]any{
				"account_id": acct, "region": "us-east-1", "relationship_type": "ec2_volume_uses_kms_key",
				"source_resource_id": volID, "target_arn": keyARN,
			}),
			envFactScoped(scopeID, "gen-1", "p-inst", "ec2_instance_posture", map[string]any{
				"account_id": acct, "region": "us-east-1", "instance_id": instID,
				"block_devices": []any{map[string]any{"volume_id": volID}},
			}),
		}

		res, err := newLiveHandler(cp, exec, envs).Handle(ctx, reducercontract.Intent{
			IntentID: "live-kms-1", ScopeID: scopeID, GenerationID: "gen-1",
			Domain: cp.Domain, EntityKeys: []string{"ec2_block_device_kms_posture_materialization:" + scopeID}, AttemptCount: 1,
		})
		if err != nil {
			t.Fatalf("KMS posture write: %v", err)
		}
		if res.CanonicalWrites != 1 {
			t.Fatalf("KMS posture CanonicalWrites = %d, want 1", res.CanonicalWrites)
		}

		// Verify native Neo4j integer predicates, string-list properties, and untouched primary node properties.
		rows, err := exec.Query(ctx, `
MATCH (n:CloudResource {uid: $uid})
WHERE n.ec2_block_device_kms_state = 'encrypted'
  AND n.ec2_block_device_volume_count = 1
  AND n.ec2_block_device_encrypted_volume_count = 1
  AND n.ec2_block_device_unencrypted_volume_count = 0
  AND n.ec2_block_device_unresolved_volume_count = 0
  AND n.ec2_block_device_kms_key_count = 1
RETURN n.name AS name, n.scope_id AS primary_scope, n.evidence_source AS primary_evidence,
       n.ec2_block_device_volume_count AS vol_count,
       n.ec2_block_device_volume_ids AS vol_ids,
       n.ec2_block_device_kms_key_ids AS key_ids,
       n.ec2_block_device_kms_scope_id AS kms_scope`,
			map[string]any{"uid": instUID})
		if err != nil {
			t.Fatalf("query KMS posture node: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("KMS posture typed WHERE matched %d rows, want 1", len(rows))
		}
		row := rows[0]
		if row["name"] != "web-01" || row["primary_scope"] != "inventory-primary" || row["primary_evidence"] != "collector/aws" {
			t.Fatalf("primary node properties clobbered: %+v", row)
		}
		if _, ok := row["vol_count"].(int64); !ok {
			t.Fatalf("vol_count = %#v (%T), want int64", row["vol_count"], row["vol_count"])
		}
		if gotVols, ok := row["vol_ids"].([]any); !ok || len(gotVols) != 1 || gotVols[0] != volID {
			t.Fatalf("ec2_block_device_volume_ids = %#v (%T), want [%s]", row["vol_ids"], row["vol_ids"], volID)
		}
		if gotKeys, ok := row["key_ids"].([]any); !ok || len(gotKeys) != 1 || gotKeys[0] != keyARN {
			t.Fatalf("ec2_block_device_kms_key_ids = %#v (%T), want [%s]", row["key_ids"], row["key_ids"], keyARN)
		}

		// Retract: removes ONLY prefixed KMS properties while preserving the EC2 node and its primary metadata.
		if _, err := newLiveHandler(cp, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-kms-2", ScopeID: scopeID, GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"ec2_block_device_kms_posture_materialization:" + scopeID}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("KMS posture retract: %v", err)
		}
		rowsAfter, err := exec.Query(ctx, `
MATCH (n:CloudResource {uid: $uid})
RETURN n.name AS name, n.scope_id AS primary_scope, n.evidence_source AS primary_evidence,
       n.ec2_block_device_kms_state AS kms_state,
       n.ec2_block_device_volume_count AS vol_count,
       n.ec2_block_device_volume_ids AS vol_ids,
       n.ec2_block_device_kms_scope_id AS kms_scope`,
			map[string]any{"uid": instUID})
		if err != nil {
			t.Fatalf("query KMS posture node after retract: %v", err)
		}
		if len(rowsAfter) != 1 {
			t.Fatalf("EC2 node deleted on property retract! count = %d, want 1", len(rowsAfter))
		}
		after := rowsAfter[0]
		if after["name"] != "web-01" || after["primary_scope"] != "inventory-primary" || after["primary_evidence"] != "collector/aws" {
			t.Fatalf("primary properties altered on retract: %+v", after)
		}
		for _, cleared := range []string{"kms_state", "vol_count", "vol_ids", "kms_scope"} {
			if after[cleared] != nil {
				t.Fatalf("KMS property %s survived retract: %#v", cleared, after[cleared])
			}
		}
	})

	t.Run("ec2_uses_profile_and_iam_instance_profile_role_write_replay_retract", func(t *testing.T) {
		cpProf := loadBundledPack(t, reducercontract.DomainEC2UsesProfileMaterialization)
		cpRole := loadBundledPack(t, reducercontract.DomainIAMInstanceProfileRoleMaterialization)
		scopeID := nonce + "-iam"
		acct := "555500005555"
		instID := "i-prof-" + nonce
		profARN := "arn:aws:iam::" + acct + ":instance-profile/prof-" + nonce
		roleARN := "arn:aws:iam::" + acct + ":role/role-" + nonce

		instUID := cloudUID(acct, "us-east-1", "aws_ec2_instance", instID)
		profUID := cloudUID(acct, "aws-global", "aws_iam_instance_profile", profARN)
		roleUID := cloudUID(acct, "aws-global", "aws_iam_role", "role-"+nonce)

		exec.seedCloudResources(ctx, t, []map[string]any{
			{"uid": instUID, "name": instID, "scope_id": scopeID, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": profUID, "name": "prof-" + nonce, "scope_id": scopeID, "evidence_source": "collector/aws", "test_nonce": nonce},
			{"uid": roleUID, "name": "role-" + nonce, "scope_id": scopeID, "evidence_source": "collector/aws", "test_nonce": nonce},
		})

		envs := []facts.Envelope{
			envFactScoped(scopeID, "gen-1", "r-prof", "aws_resource", map[string]any{
				"account_id": acct, "region": "aws-global",
				"resource_type": "aws_iam_instance_profile", "resource_id": profARN, "arn": profARN,
				"attributes": map[string]any{"role_arns": []any{roleARN}},
			}),
			envFactScoped(scopeID, "gen-1", "r-role", "aws_resource", map[string]any{
				"account_id": acct, "region": "aws-global",
				"resource_type": "aws_iam_role", "resource_id": "role-" + nonce, "arn": roleARN,
			}),
			envFactScoped(scopeID, "gen-1", "p-inst", "ec2_instance_posture", map[string]any{
				"account_id": acct, "region": "us-east-1",
				"instance_id": instID, "instance_profile_arn": profARN,
			}),
		}

		// Write + idempotent replay (2 passes).
		for attempt := 1; attempt <= 2; attempt++ {
			if _, err := newLiveHandler(cpProf, exec, envs).Handle(ctx, reducercontract.Intent{
				IntentID: fmt.Sprintf("live-prof-%d", attempt), ScopeID: scopeID, GenerationID: "gen-1",
				Domain: cpProf.Domain, EntityKeys: []string{"ec2_uses_profile_materialization:" + scopeID}, AttemptCount: attempt,
			}); err != nil {
				t.Fatalf("ec2_uses_profile pass %d: %v", attempt, err)
			}
			if _, err := newLiveHandler(cpRole, exec, envs).Handle(ctx, reducercontract.Intent{
				IntentID: fmt.Sprintf("live-role-%d", attempt), ScopeID: scopeID, GenerationID: "gen-1",
				Domain: cpRole.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeID}, AttemptCount: attempt,
			}); err != nil {
				t.Fatalf("iam_instance_profile_role pass %d: %v", attempt, err)
			}
		}

		// Verify exactly 1 USES_PROFILE and 1 HAS_ROLE edge.
		rows, err := exec.Query(ctx, `
MATCH (i:CloudResource {uid: $inst})-[u:USES_PROFILE]->(p:CloudResource {uid: $prof})-[h:HAS_ROLE]->(r:CloudResource {uid: $role})
RETURN u.resolution_mode AS u_mode, h.resolution_mode AS h_mode`,
			map[string]any{"inst": instUID, "prof": profUID, "role": roleUID})
		if err != nil {
			t.Fatalf("query USES_PROFILE + HAS_ROLE chain: %v", err)
		}
		if len(rows) != 1 || rows[0]["u_mode"] != "arn" || rows[0]["h_mode"] != "arn" {
			t.Fatalf("chain rows = %+v, want 1 row with resolution_mode=arn", rows)
		}

		// Retract both packs and verify edges are gone while all 3 CloudResource nodes remain.
		if _, err := newLiveHandler(cpProf, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-prof-retract", ScopeID: scopeID, GenerationID: "gen-2",
			Domain: cpProf.Domain, EntityKeys: []string{"ec2_uses_profile_materialization:" + scopeID}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("ec2_uses_profile retract: %v", err)
		}
		if _, err := newLiveHandler(cpRole, exec, nil).Handle(ctx, reducercontract.Intent{
			IntentID: "live-role-retract", ScopeID: scopeID, GenerationID: "gen-2",
			Domain: cpRole.Domain, EntityKeys: []string{"aws_resource_materialization:" + scopeID}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("iam_instance_profile_role retract: %v", err)
		}

		edgeRows, err := exec.Query(ctx, `MATCH (:CloudResource)-[e:USES_PROFILE|HAS_ROLE]->(:CloudResource) WHERE e.scope_id = $scope RETURN count(e) AS c`,
			map[string]any{"scope": scopeID})
		if err != nil {
			t.Fatalf("query edges after retract: %v", err)
		}
		if edgeRows[0]["c"].(int64) != 0 {
			t.Fatalf("remaining USES_PROFILE|HAS_ROLE count = %v, want 0", edgeRows[0]["c"])
		}
		nodeRows, err := exec.Query(ctx, `MATCH (n:CloudResource) WHERE n.uid IN $uids RETURN n.uid AS uid`,
			map[string]any{"uids": []string{instUID, profUID, roleUID}})
		if err != nil {
			t.Fatalf("query CloudResource nodes after retract: %v", err)
		}
		gotUIDs := make([]string, 0, len(nodeRows))
		for _, nr := range nodeRows {
			gotUIDs = append(gotUIDs, nr["uid"].(string))
		}
		slices.Sort(gotUIDs)
		wantUIDs := []string{instUID, profUID, roleUID}
		slices.Sort(wantUIDs)
		if !slices.Equal(gotUIDs, wantUIDs) {
			t.Fatalf("surviving CloudResource nodes = %v, want %v", gotUIDs, wantUIDs)
		}
	})
}
