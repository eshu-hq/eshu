// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package logs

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

type logsBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openLogsBoltRunner(t *testing.T) *logsBoltRunner {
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
	runner := &logsBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *logsBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *logsBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *logsBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *logsBoltRunner) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

func assertLogsCount(ctx context.Context, t *testing.T, runner *logsBoltRunner, cypher string, params map[string]any, want int64, label string) {
	t.Helper()
	rows, err := runner.Query(ctx, cypher, params)
	if err != nil {
		t.Fatalf("%s query error: %v", label, err)
	}
	if len(rows) != 1 {
		t.Fatalf("%s row count = %d, want 1", label, len(rows))
	}
	got, ok := rows[0]["cnt"].(int64)
	if !ok {
		t.Fatalf("%s cnt type = %T, want int64", label, rows[0]["cnt"])
	}
	if got != want {
		t.Fatalf("%s count = %d, want %d", label, got, want)
	}
}

func TestUnifiedLogsToWriterLiveProjectionRetryAndRetract(t *testing.T) {
	ctx := context.Background()
	runner := openLogsBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		phase2Evidence = "reducer/unified-logs-to"
		phase1Evidence = "reducer/s3-logs-to"
		marker         = "live-unified-logs:12305"
		scopeIn        = "aws:123050001:us-east-1:s3"
		scopeOut       = "aws:123059999:us-east-1:s3"
		albIn          = "aws:123050001:us-east-1:aws_elbv2_load_balancer:alb-in"
		wafIn          = "aws:123050001:us-east-1:aws_wafv2_web_acl:waf-in"
		s3In           = "aws:123050001:us-east-1:aws_s3_bucket:logs-in"
		cwIn           = "aws:123050001:us-east-1:aws_cloudwatch_logs_log_group:cw-in"
		s3SrcIn        = "aws:123050001:us-east-1:aws_s3_bucket:src-in"
		s3Missing      = "aws:123050001:us-east-1:aws_s3_bucket:logs-missing"
		albOut         = "aws:123059999:us-east-1:aws_elbv2_load_balancer:alb-out"
		s3Out          = "aws:123059999:us-east-1:aws_s3_bucket:logs-out"
	)

	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = runner.Execute(cleanCtx, sourcecypher.Statement{
			Cypher:     `MATCH (n {marker: $marker}) DETACH DELETE n`,
			Parameters: map[string]any{"marker": marker},
		})
	}
	cleanup()
	t.Cleanup(cleanup)

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `CREATE
       (:CloudResource {uid: $albIn, marker: $marker}),
       (:CloudResource {uid: $wafIn, marker: $marker}),
       (:CloudResource {uid: $s3In, marker: $marker}),
       (:CloudResource {uid: $cwIn, marker: $marker}),
       (:CloudResource {uid: $s3SrcIn, marker: $marker}),
       (:CloudResource {uid: $albOut, marker: $marker}),
       (:CloudResource {uid: $s3Out, marker: $marker})`,
		Parameters: map[string]any{
			"albIn": albIn, "wafIn": wafIn, "s3In": s3In, "cwIn": cwIn,
			"s3SrcIn": s3SrcIn, "albOut": albOut, "s3Out": s3Out, "marker": marker,
		},
	}); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	// Seed a Phase 1 s3-logs-to LOGS_TO edge in scopeIn to prove Phase 2 retract leaves Phase 1 untouched.
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `MATCH (src:CloudResource {uid: $src}), (dst:CloudResource {uid: $dst})
MERGE (src)-[r:LOGS_TO]->(dst)
SET r.scope_id = $scope_id, r.generation_id = 'gen-1', r.evidence_source = $evidence`,
		Parameters: map[string]any{
			"src": s3SrcIn, "dst": s3In, "scope_id": scopeIn, "evidence": phase1Evidence,
		},
	}); err != nil {
		t.Fatalf("seed Phase 1 LOGS_TO edge: %v", err)
	}

	writer := NewUnifiedLogsToWriter(runner, 0)
	inRows := []map[string]any{
		{
			"source_uid": albIn, "target_uid": s3In,
			"relationship_type": string(edgetype.LogsTo),
			"log_source_type":   "alb_access_logs", "log_source_types": []string{"alb_access_logs"},
			"target_service_type": "aws_s3_bucket", "resolution_mode": "name", "source_fact_ids": []string{"f-alb-1"},
		},
		{
			"source_uid": wafIn, "target_uid": cwIn,
			"relationship_type": string(edgetype.LogsTo),
			"log_source_type":   "waf_logs", "log_source_types": []string{"waf_logs"},
			"target_service_type": "aws_cloudwatch_logs_log_group", "resolution_mode": "arn_exact", "source_fact_ids": []string{"f-waf-1"},
		},
		{
			"source_uid": albIn, "target_uid": s3Missing,
			"relationship_type": string(edgetype.LogsTo),
			"log_source_type":   "alb_access_logs", "log_source_types": []string{"alb_access_logs"},
			"target_service_type": "aws_s3_bucket", "resolution_mode": "name", "source_fact_ids": []string{"f-alb-missing"},
		},
	}
	outRows := []map[string]any{{
		"source_uid": albOut, "target_uid": s3Out,
		"relationship_type": string(edgetype.LogsTo),
		"log_source_type":   "alb_access_logs", "log_source_types": []string{"alb_access_logs"},
		"target_service_type": "aws_s3_bucket", "resolution_mode": "name", "source_fact_ids": []string{"f-alb-out"},
	}}

	// Execute twice to prove idempotent retry produces exactly 1 relationship per pair.
	for attempt := range 2 {
		if err := writer.WriteUnifiedLogsToEdges(ctx, inRows, scopeIn, "gen-1", phase2Evidence); err != nil {
			t.Fatalf("WriteUnifiedLogsToEdges(in attempt %d): %v", attempt, err)
		}
	}
	if err := writer.WriteUnifiedLogsToEdges(ctx, outRows, scopeOut, "gen-1", phase2Evidence); err != nil {
		t.Fatalf("WriteUnifiedLogsToEdges(out): %v", err)
	}

	edgeQ := fmt.Sprintf("MATCH (:CloudResource {uid: $src})-[r:%s]->(:CloudResource {uid: $dst}) RETURN count(r) AS cnt", edgetype.LogsTo)
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": albIn, "dst": s3In}, 1, "in-scope ALB LOGS_TO idempotent")
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": wafIn, "dst": cwIn}, 1, "in-scope WAF LOGS_TO idempotent")
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": albOut, "dst": s3Out}, 1, "out-of-scope ALB LOGS_TO written")
	assertLogsCount(ctx, t, runner, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": s3Missing}, 0, "absent target never fabricated")

	if err := writer.RetractUnifiedLogsToEdges(ctx, []string{scopeIn}, "gen-1", phase2Evidence); err != nil {
		t.Fatalf("RetractUnifiedLogsToEdges: %v", err)
	}

	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": albIn, "dst": s3In}, 0, "in-scope Phase 2 ALB LOGS_TO retracted")
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": wafIn, "dst": cwIn}, 0, "in-scope Phase 2 WAF LOGS_TO retracted")
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": s3SrcIn, "dst": s3In}, 1, "in-scope Phase 1 s3-logs-to LOGS_TO survives")
	assertLogsCount(ctx, t, runner, edgeQ, map[string]any{"src": albOut, "dst": s3Out}, 1, "out-of-scope Phase 2 LOGS_TO survives")
	for _, uid := range []string{albIn, wafIn, s3In, cwIn, s3SrcIn, albOut, s3Out} {
		assertLogsCount(ctx, t, runner, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": uid}, 1, "endpoint CloudResource survives")
	}
}
