// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package lateral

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

type lateralBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openLateralBoltRunner(t *testing.T) *lateralBoltRunner {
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
	runner := &lateralBoltRunner{driver: driver, database: database}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return runner
}

func (r *lateralBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *lateralBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *lateralBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *lateralBoltRunner) Query(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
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

func assertLateralCount(ctx context.Context, t *testing.T, runner *lateralBoltRunner, cypher string, params map[string]any, want int64, label string) {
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

func TestVPCLateralReachabilityWriterLiveProjectionAndRetract(t *testing.T) {
	ctx := context.Background()
	runner := openLateralBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		evidenceSource = "reducer/vpc-lateral-reachability"
		marker         = "live-lateral:12305"
		scopeIn        = "aws:123050001:us-east-1:ec2"
		scopeOut       = "aws:123059999:us-east-1:ec2"
		srcIn          = "aws:123050001:us-east-1:aws_ec2_instance:i-in-1"
		dstIn          = "aws:123050001:us-east-1:aws_opensearch_domain:os-in-1"
		missingDst     = "aws:123050001:us-east-1:aws_opensearch_domain:os-missing"
		srcOut         = "aws:123059999:us-east-1:aws_ec2_instance:i-out-1"
		dstOut         = "aws:123059999:us-east-1:aws_rds_db_instance:db-out-1"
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
       (:CloudResource {uid: $srcIn, marker: $marker}),
       (:CloudResource {uid: $dstIn, marker: $marker}),
       (:CloudResource {uid: $srcOut, marker: $marker}),
       (:CloudResource {uid: $dstOut, marker: $marker})`,
		Parameters: map[string]any{
			"srcIn": srcIn, "dstIn": dstIn,
			"srcOut": srcOut, "dstOut": dstOut,
			"marker": marker,
		},
	}); err != nil {
		t.Fatalf("seed lateral CloudResource endpoints: %v", err)
	}

	writer := NewVPCLateralReachabilityWriter(runner, 0)
	makeRows := func(srcUID, dstUID, targetPosture string) []map[string]any {
		return []map[string]any{{
			"relationship_type":   string(edgetype.CanReachLaterally),
			"source_uid":          srcUID,
			"target_uid":          dstUID,
			"protocols":           []string{"tcp"},
			"port_ranges":         []string{"443-443"},
			"reachability_scope":  "same_vpc",
			"via_sg_uids":         []string{"sg-live-1"},
			"via_rule_uids":       []string{"sgr-live-1"},
			"via_network_uids":    []string{"vpc-live-1"},
			"target_auth_posture": targetPosture,
			"resolution_mode":     "sg_vpc_topology",
			"confidence_tier":     "rule_evaluated",
			"source_fact_ids":     []string{"fact-live-1"},
		}}
	}

	// Write existing pair + absent target pair to prove MATCH-MATCH never fabricates missing CloudResource.
	inRows := append(makeRows(srcIn, dstIn, "unauthenticated"), makeRows(srcIn, missingDst, "unknown")...)
	if err := writer.WriteVPCLateralReachabilityEdges(ctx, inRows, scopeIn, "gen-1", evidenceSource); err != nil {
		t.Fatalf("WriteVPCLateralReachabilityEdges(in): %v", err)
	}
	if err := writer.WriteVPCLateralReachabilityEdges(ctx, makeRows(srcOut, dstOut, "unknown"), scopeOut, "gen-1", evidenceSource); err != nil {
		t.Fatalf("WriteVPCLateralReachabilityEdges(out): %v", err)
	}

	edgeQ := fmt.Sprintf("MATCH (:CloudResource {uid: $src})-[r:%s]->(:CloudResource {uid: $dst}) RETURN count(r) AS cnt", edgetype.CanReachLaterally)
	assertLateralCount(ctx, t, runner, edgeQ, map[string]any{"src": srcIn, "dst": dstIn}, 1, "in-scope CAN_REACH_LATERALLY written")
	assertLateralCount(ctx, t, runner, edgeQ, map[string]any{"src": srcOut, "dst": dstOut}, 1, "out-of-scope CAN_REACH_LATERALLY written")
	assertLateralCount(ctx, t, runner, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": missingDst}, 0, "absent target never fabricated")

	if err := writer.RetractVPCLateralReachabilityEdges(ctx, []string{scopeIn}, "gen-1", evidenceSource); err != nil {
		t.Fatalf("RetractVPCLateralReachabilityEdges: %v", err)
	}

	assertLateralCount(ctx, t, runner, edgeQ, map[string]any{"src": srcIn, "dst": dstIn}, 0, "in-scope CAN_REACH_LATERALLY retracted")
	assertLateralCount(ctx, t, runner, edgeQ, map[string]any{"src": srcOut, "dst": dstOut}, 1, "out-of-scope CAN_REACH_LATERALLY survives")
	for _, uid := range []string{srcIn, dstIn, srcOut, dstOut} {
		assertLateralCount(ctx, t, runner, `MATCH (c:CloudResource {uid: $uid}) RETURN count(c) AS cnt`, map[string]any{"uid": uid}, 1, "endpoint CloudResource survives")
	}
}
