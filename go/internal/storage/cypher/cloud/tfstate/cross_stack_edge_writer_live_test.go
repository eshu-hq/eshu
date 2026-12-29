// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package tfstate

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

type tfstateBoltRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openTfstateBoltRunner(t *testing.T) *tfstateBoltRunner {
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
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USER")); user != "" {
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
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return &tfstateBoltRunner{driver: driver, database: database}
}

func (r *tfstateBoltRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return r.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (r *tfstateBoltRunner) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (r *tfstateBoltRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *tfstateBoltRunner) QueryCount(ctx context.Context, cypher string, params map[string]any) (int64, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: r.database,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return 0, err
	}
	rec, err := res.Single(ctx)
	if err != nil {
		return 0, err
	}
	val, ok := rec.Get("c")
	if !ok {
		return 0, fmt.Errorf("missing count column c")
	}
	count, ok := val.(int64)
	if !ok {
		return 0, fmt.Errorf("count column type = %T, want int64", val)
	}
	return count, nil
}

func TestCrossStackEdgeWriterLiveIdempotentAndRetractNeo4j(t *testing.T) {
	ctx := context.Background()
	runner := openTfstateBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		scopePrimary = "aws:123070001:us-east-1"
		scopeOther   = "aws:123079999:us-east-1"
		genID        = "gen-12307-live-1"
		tsrMod       = "tsr:12307:mod-asg"
		tsrRemote    = "tsr:12307:remote-net"
		tsrData      = "tsr:12307:data-tg"
		tsrTag       = "tsr:12307:tag-bkt"
		tsrOther     = "tsr:12307:other-keep"
		modUID       = "mod:12307:app"
		backendUID   = "backend:12307:net"
		cloudTGUID   = "cr:12307:tg"
		cloudBktUID  = "cr:12307:bkt"
	)

	cleanup := func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`,
			Parameters: map[string]any{
				"uids": []string{tsrMod, tsrRemote, tsrData, tsrTag, tsrOther, modUID, backendUID, cloudTGUID, cloudBktUID},
			},
		})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `
UNWIND $tsrs AS uid MERGE (s:TerraformStateResource {uid: uid}) SET s.id = uid
WITH 1 AS _
MERGE (:TerraformModule {uid: $mod_uid})
MERGE (:TerraformBackend {uid: $backend_uid})
WITH 1 AS _
UNWIND $clouds AS cuid MERGE (c:CloudResource {uid: cuid}) SET c.id = cuid`,
		Parameters: map[string]any{
			"tsrs":        []string{tsrMod, tsrRemote, tsrData, tsrTag, tsrOther},
			"mod_uid":     modUID,
			"backend_uid": backendUID,
			"clouds":      []string{cloudTGUID, cloudBktUID},
		},
	}); err != nil {
		t.Fatalf("seed endpoint nodes: %v", err)
	}

	writer := NewCrossStackEdgeWriter(runner, 100)

	writeAll := func(scopeID string, srcMod, srcRem, srcData, srcTag string) {
		t.Helper()
		if err := writer.WriteAppliedFromModuleEdges(ctx, []map[string]any{{
			"source_uid": srcMod, "target_uid": modUID,
			"module_address": "module.app", "module_source": "terraform-aws-modules/autoscaling/aws",
			"resolution_mode": "module_address_exact",
		}}, scopeID, genID, EvidenceSourceCrossStack); err != nil {
			t.Fatalf("WriteAppliedFromModuleEdges(%s): %v", scopeID, err)
		}
		if err := writer.WriteReadsRemoteStateEdges(ctx, []map[string]any{{
			"source_uid": srcRem, "target_uid": backendUID,
			"backend_kind": "s3", "locator_hash": "hash-net",
			"output_names": []string{"vpc_id"}, "resolution_mode": "locator_hash_exact",
		}}, scopeID, genID, EvidenceSourceCrossStack); err != nil {
			t.Fatalf("WriteReadsRemoteStateEdges(%s): %v", scopeID, err)
		}
		if err := writer.WriteReadsCloudResourceEdges(ctx, []map[string]any{{
			"source_uid": srcData, "target_uid": cloudTGUID,
			"data_source_type": "aws_lb_target_group", "resolution_mode": "arn_exact",
		}}, scopeID, genID, EvidenceSourceCrossStack); err != nil {
			t.Fatalf("WriteReadsCloudResourceEdges(%s): %v", scopeID, err)
		}
		if err := writer.WriteTagCorrelatedWithEdges(ctx, []map[string]any{{
			"source_uid": srcTag, "target_uid": cloudBktUID,
			"matched_tag_keys": []string{"terraform_stack"}, "normalized_tag_signature": "terraform_stack=payments",
			"match_cardinality": "unique", "confidence": 0.65, "resolution_mode": "normalized_tag_exact",
		}}, scopeID, genID, EvidenceSourceTagCorrelation); err != nil {
			t.Fatalf("WriteTagCorrelatedWithEdges(%s): %v", scopeID, err)
		}
	}

	// Write primary scope TWICE (proves idempotent retry without duplicate edges) + write sibling scope!
	writeAll(scopePrimary, tsrMod, tsrRemote, tsrData, tsrTag)
	writeAll(scopePrimary, tsrMod, tsrRemote, tsrData, tsrTag)
	writeAll(scopeOther, tsrOther, tsrOther, tsrOther, tsrOther)

	assertEdgeCounts := func(scopeID string, want int64) {
		t.Helper()
		for _, spec := range []struct {
			rel    string
			source string
		}{
			{"APPLIED_FROM_MODULE", EvidenceSourceCrossStack},
			{"READS_REMOTE_STATE", EvidenceSourceCrossStack},
			{"READS_CLOUD_RESOURCE", EvidenceSourceCrossStack},
			{"TAG_CORRELATED_WITH", EvidenceSourceTagCorrelation},
		} {
			got, err := runner.QueryCount(ctx,
				fmt.Sprintf(`MATCH ()-[rel:%s]->() WHERE rel.scope_id = $scope AND rel.evidence_source = $ev RETURN count(rel) AS c`, spec.rel),
				map[string]any{"scope": scopeID, "ev": spec.source},
			)
			if err != nil {
				t.Fatalf("count %s for %s: %v", spec.rel, scopeID, err)
			}
			if got != want {
				t.Fatalf("%s count for scope %q = %d, want %d", spec.rel, scopeID, got, want)
			}
		}
	}

	assertEdgeCounts(scopePrimary, 1)
	assertEdgeCounts(scopeOther, 1)

	// Retract ONLY scopePrimary across all 4 edge types; scopeOther AND all endpoint nodes MUST survive!
	if err := writer.RetractAppliedFromModuleEdges(ctx, []string{scopePrimary}, genID, EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractAppliedFromModuleEdges: %v", err)
	}
	if err := writer.RetractReadsRemoteStateEdges(ctx, []string{scopePrimary}, genID, EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractReadsRemoteStateEdges: %v", err)
	}
	if err := writer.RetractReadsCloudResourceEdges(ctx, []string{scopePrimary}, genID, EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractReadsCloudResourceEdges: %v", err)
	}
	if err := writer.RetractTagCorrelatedWithEdges(ctx, []string{scopePrimary}, genID, EvidenceSourceTagCorrelation); err != nil {
		t.Fatalf("RetractTagCorrelatedWithEdges: %v", err)
	}

	assertEdgeCounts(scopePrimary, 0)
	assertEdgeCounts(scopeOther, 1)

	// Endpoint nodes MUST survive edge retraction.
	nodesSurviving, err := runner.QueryCount(ctx,
		`MATCH (n) WHERE n.uid IN $uids RETURN count(n) AS c`,
		map[string]any{"uids": []string{tsrMod, tsrRemote, tsrData, tsrTag, modUID, backendUID, cloudTGUID, cloudBktUID}},
	)
	if err != nil || nodesSurviving != 8 {
		t.Fatalf("surviving endpoint nodes = %d (err=%v), want 8", nodesSurviving, err)
	}
}
