// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package resource_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/resource"
)

// TestCloudResourceNodeWriterLiveScopeIDSurvivesBlankReplay is the live
// Neo4j proof for #12427: the canonical writer stamps the row's source
// scope_id on the CloudResource node, a replayed or partial row with a blank
// or missing scope_id keeps the stamped value instead of erasing it, and a
// later owner-ledger winner's non-empty scope_id replaces it. It runs under
// -tags live_nornicdb_answer_truth against the Bolt backend named by
// ESHU_CYPHER_BOLT_DSN or ESHU_NEO4J_URI.
func TestCloudResourceNodeWriterLiveScopeIDSurvivesBlankReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	exec := openScopeIDLiveExecutor(ctx, t)
	uid := "cloud:test:eshu:cloudresource-scope-live:" + cloudResourceNodeWriterLiveTestRunID(t)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_ = exec.Execute(cleanupCtx, sourcecypher.Statement{
			Cypher:     `MATCH (r:CloudResource {uid: $uid}) DETACH DELETE r`,
			Parameters: map[string]any{"uid": uid},
		})
	})

	writer := resource.NewCloudResourceNodeWriter(exec, 0)
	steps := []struct {
		name string
		row  map[string]any
		want string
	}{
		{"first write stamps the source scope", map[string]any{"uid": uid, "resource_type": "aws_ec2_vpc", "scope_id": "aws:scope-a"}, "aws:scope-a"},
		{"blank scope replay keeps it", map[string]any{"uid": uid, "resource_type": "aws_ec2_vpc", "scope_id": ""}, "aws:scope-a"},
		{"missing scope key keeps it", map[string]any{"uid": uid, "resource_type": "aws_ec2_vpc"}, "aws:scope-a"},
		{"new winner scope replaces it", map[string]any{"uid": uid, "resource_type": "aws_ec2_vpc", "scope_id": "aws:scope-b"}, "aws:scope-b"},
	}
	for _, step := range steps {
		if err := writer.WriteCloudResourceNodes(ctx, []map[string]any{step.row}, "test/cloudresource-scope-live"); err != nil {
			t.Fatalf("%s: WriteCloudResourceNodes() error = %v", step.name, err)
		}
		got, err := readCloudResourceScopeID(ctx, exec, uid)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got != step.want {
			t.Fatalf("%s: scope_id = %q, want %q", step.name, got, step.want)
		}
	}
}

// openScopeIDLiveExecutor opens a NoAuth Bolt driver on the live backend the
// live_nornicdb_answer_truth runner exports, failing rather than skipping when
// it is unset so the proof cannot pass vacuously under the tag.
func openScopeIDLiveExecutor(ctx context.Context, t *testing.T) liveCloudResourceExecutor {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_nornicdb_answer_truth")
	}
	database := "neo4j"
	for _, key := range []string{"ESHU_CYPHER_BOLT_DATABASE", "ESHU_LIVE_GRAPH_DATABASE", "ESHU_NEO4J_DATABASE"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			database = v
			break
		}
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, neo4jdriver.NoAuth())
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
	return liveCloudResourceExecutor{driver: driver, database: database}
}

// readCloudResourceScopeID returns the node's scope_id, failing on a missing
// node, a null, or a non-string value rather than collapsing them to "".
func readCloudResourceScopeID(ctx context.Context, e liveCloudResourceExecutor, uid string) (string, error) {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: e.database,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, `MATCH (r:CloudResource {uid: $uid}) RETURN r.scope_id AS v`, map[string]any{"uid": uid})
	if err != nil {
		return "", fmt.Errorf("run scope_id read: %w", err)
	}
	record, err := result.Single(ctx)
	if err != nil {
		return "", fmt.Errorf("collect scope_id read: %w", err)
	}
	value, _ := record.Get("v")
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("read scope_id: got %T (%v), want string", value, value)
	}
	return s, nil
}
