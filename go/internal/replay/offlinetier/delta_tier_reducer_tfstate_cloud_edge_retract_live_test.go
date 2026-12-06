// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package offlinetier_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	tfstatecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/tfstate"
)

const (
	tfstateCloudEdgeMarker         = "replay-tfstate-cloud-edge"
	tfstateCloudEvidenceSource     = "reducer/tfstate-cloud"
	tfstateCloudStateScopeA        = "state_snapshot:s3:replay-tfstate-cloud-a"
	tfstateCloudStateScopeB        = "state_snapshot:s3:replay-tfstate-cloud-b"
	tfstateCloudAWSScopeIn         = "replay-tfstate-cloud:aws-in"
	tfstateCloudAWSScopeOut        = "replay-tfstate-cloud:aws-out"
	tfstateCloudGenerationID       = "gen-1"
	tfstateCloudStateNodeInUID     = "replay-tfstate-cloud:state-in"
	tfstateCloudStateNodeOutUID    = "replay-tfstate-cloud:state-out"
	tfstateCloudResourceNodeInUID  = "replay-tfstate-cloud:cloud-in"
	tfstateCloudResourceNodeOutUID = "replay-tfstate-cloud:cloud-out"
)

func openTfstateCloudLiveExecutor(ctx context.Context, t *testing.T) liveExecutor {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatal("ESHU_CYPHER_BOLT_DSN or ESHU_NEO4J_URI is required")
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
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = driver.Close(closeCtx)
	})
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	return newLiveExecutor(driver, database)
}

// TestReducerTerraformStateCloudAppliedAsEdgeRetractGraphTruth proves
// AppliedAsEdgeWriter deletes only in-scope APPLIED_AS edges on a real Neo4j
// backend, leaves out-of-scope APPLIED_AS edges intact, never dispatches DELETE
// through ExecuteGroup, and preserves TerraformStateResource and CloudResource
// endpoint nodes across retraction.
func TestReducerTerraformStateCloudAppliedAsEdgeRetractGraphTruth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	exec := openTfstateCloudLiveExecutor(ctx, t)
	cleanupTfstateCloudEdgeScope(ctx, t, exec)
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		cleanupTfstateCloudEdgeScope(cleanCtx, t, exec)
	})

	seedTfstateCloudEdgeNodes(ctx, t, exec)

	writer := tfstatecypher.NewAppliedAsEdgeWriter(exec, 0)
	writeEdge := func(stateUID, cloudUID, awsScope, stateScope string) {
		t.Helper()
		if err := writer.WriteAppliedAsEdges(ctx, []map[string]any{{
			"source_uid":          stateUID,
			"target_uid":          cloudUID,
			"relationship_type":   "APPLIED_AS",
			"resolution_mode":     tfstatecypher.ResolutionModeARNExact,
			"resource_type":       "aws_s3_bucket",
			"state_scope_id":      stateScope,
			"state_generation_id": "state-gen-1",
		}}, awsScope, tfstateCloudGenerationID, tfstateCloudEvidenceSource); err != nil {
			t.Fatalf("WriteAppliedAsEdges(%s, %s, %s): %v", stateUID, cloudUID, awsScope, err)
		}
	}
	writeEdge(tfstateCloudStateNodeInUID, tfstateCloudResourceNodeInUID, tfstateCloudAWSScopeIn, tfstateCloudStateScopeA)
	writeEdge(tfstateCloudStateNodeOutUID, tfstateCloudResourceNodeOutUID, tfstateCloudAWSScopeOut, tfstateCloudStateScopeB)

	edgeQ := "MATCH (:TerraformStateResource {uid: $s})-[r:APPLIED_AS]->(:CloudResource {uid: $c}) RETURN count(r)"
	inParams := map[string]any{"s": tfstateCloudStateNodeInUID, "c": tfstateCloudResourceNodeInUID}
	outParams := map[string]any{"s": tfstateCloudStateNodeOutUID, "c": tfstateCloudResourceNodeOutUID}

	assertEdgeCount(ctx, t, exec, edgeQ, inParams, 1, "write: in-scope APPLIED_AS present")
	assertEdgeCount(ctx, t, exec, edgeQ, outParams, 1, "write: out-of-scope APPLIED_AS present")

	if err := writer.RetractAppliedAsEdges(ctx, []string{tfstateCloudAWSScopeIn}, tfstateCloudGenerationID, tfstateCloudEvidenceSource); err != nil {
		t.Fatalf("RetractAppliedAsEdges: %v", err)
	}

	assertEdgeCount(ctx, t, exec, edgeQ, inParams, 0, "retract: in-scope APPLIED_AS removed")
	assertEdgeCount(ctx, t, exec, edgeQ, outParams, 1, "retract: out-of-scope APPLIED_AS survives")

	assertEdgeCount(ctx, t, exec, "MATCH (n:TerraformStateResource {uid: $u}) RETURN count(n)", map[string]any{"u": tfstateCloudStateNodeInUID}, 1, "TerraformStateResource node survives retract")
	assertEdgeCount(ctx, t, exec, "MATCH (n:CloudResource {uid: $u}) RETURN count(n)", map[string]any{"u": tfstateCloudResourceNodeInUID}, 1, "CloudResource node survives retract")
}

func seedTfstateCloudEdgeNodes(ctx context.Context, t *testing.T, exec liveExecutor) {
	t.Helper()
	stmt := cypher.Statement{
		Cypher: `CREATE
       (:TerraformStateResource {uid: $stateIn, marker: $marker}),
       (:TerraformStateResource {uid: $stateOut, marker: $marker}),
       (:CloudResource {uid: $cloudIn, marker: $marker}),
       (:CloudResource {uid: $cloudOut, marker: $marker})`,
		Parameters: map[string]any{
			"stateIn":  tfstateCloudStateNodeInUID,
			"stateOut": tfstateCloudStateNodeOutUID,
			"cloudIn":  tfstateCloudResourceNodeInUID,
			"cloudOut": tfstateCloudResourceNodeOutUID,
			"marker":   tfstateCloudEdgeMarker,
		},
	}
	if err := exec.Execute(ctx, stmt); err != nil {
		t.Fatalf("seed tfstate-cloud edge nodes: %v", err)
	}
}

func cleanupTfstateCloudEdgeScope(ctx context.Context, t *testing.T, exec liveExecutor) {
	t.Helper()
	stmt := cypher.Statement{
		Cypher:     `MATCH (n {marker: $marker}) DETACH DELETE n`,
		Parameters: map[string]any{"marker": tfstateCloudEdgeMarker},
	}
	if err := exec.Execute(ctx, stmt); err != nil {
		t.Fatalf("cleanup tfstate-cloud edge scope: %v", err)
	}
}
