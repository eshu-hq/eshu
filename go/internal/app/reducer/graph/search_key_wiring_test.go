// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

type infraSearchKeyRecorder struct{ calls []sourcecypher.Statement }

func (r *infraSearchKeyRecorder) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return nil
}

// TestReducerWiringResolvesInfraSearchKeyFromGraphBackend proves the reducer
// resolves the #7245 dialect from the configured graph backend through
// LoadBackend and keys the CloudResource and EC2Instance writers
// on Neo4j.
func TestReducerWiringResolvesInfraSearchKeyFromGraphBackend(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{{"uid": "u1", "name": "n"}}
	backend, searchKey, err := LoadBackend(func(key string) string {
		if key == "ESHU_GRAPH_BACKEND" {
			return "neo4j"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadBackend(neo4j) error = %v", err)
	}
	if string(backend) != "neo4j" {
		t.Fatalf("LoadBackend(neo4j) backend = %q", backend)
	}
	rec := &infraSearchKeyRecorder{}
	cloud, ec2 := newSearchKeyedCloudNodeWriters(rec, 0, searchKey)
	if err := cloud.WriteCloudResourceNodes(context.Background(), rows, "x"); err != nil {
		t.Fatal(err)
	}
	if err := ec2.WriteEC2InstanceNodes(context.Background(), rows, "x"); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("neo4j executed %d statements, want 2", len(rec.calls))
	}
	for i, call := range rec.calls {
		if !strings.HasSuffix(call.Cypher, "\n"+search.Clause("r")) {
			t.Errorf("neo4j statement %d missing infra search key suffix:\n%s", i, call.Cypher)
		}
	}
}

// TestReducerCanonicalGraphWritersCarryInfraSearchKeyDialect proves the
// dialect buildReducerService resolves reaches the gated cloudResourceNode and
// ec2InstanceNode writers through NewCanonicalWriters on Neo4j.
func TestReducerCanonicalGraphWritersCarryInfraSearchKeyDialect(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{{"uid": "u1", "name": "n"}}
	_, searchKey, err := LoadBackend(func(key string) string {
		if key == "ESHU_GRAPH_BACKEND" {
			return "neo4j"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadBackend(neo4j) error = %v", err)
	}
	rec := &infraSearchKeyRecorder{}
	writers := NewCanonicalWriters(rec, nil, 0, nil, nil, searchKey)
	if err := writers.CloudResourceNode.WriteCloudResourceNodes(context.Background(), rows, "x"); err != nil {
		t.Fatal(err)
	}
	if err := writers.EC2InstanceNode.WriteEC2InstanceNodes(context.Background(), rows, "x"); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("neo4j executed %d statements, want 2", len(rec.calls))
	}
	keyed := 0
	for _, call := range rec.calls {
		if strings.Contains(call.Cypher, search.Clause("r")) {
			keyed++
		}
	}
	if keyed != 2 {
		t.Errorf("neo4j keyed statements = %d, want 2", keyed)
	}
}
