// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"errors"
	"strings"
	"testing"

	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

func TestNewCanonicalWritersWiresKubernetesWorkloadRetraction(t *testing.T) {
	t.Parallel()

	searchKey, err := search.DialectForBackend("neo4j")
	if err != nil {
		t.Fatalf("DialectForBackend(neo4j) error = %v", err)
	}
	rec := &infraSearchKeyRecorder{}
	writers := NewCanonicalWriters(rec, nil, 0, nil, nil, searchKey)
	if err := writers.KubernetesWorkloadNode.RetractStaleKubernetesWorkloadNodes(
		context.Background(), "prod-eks", "k8s://prod-eks", "gen-2", "2026-12-31T18:00:00.000000000Z}", "reducer/kubernetes-workloads",
	); err != nil {
		t.Fatalf("RetractStaleKubernetesWorkloadNodes() error = %v", err)
	}
	if len(rec.calls) != 1 || rec.calls[0].Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("calls = %+v, want 1 OperationCanonicalRetract call", rec.calls)
	}
}

type failingBeginner struct{ err error }

func (f failingBeginner) Begin(context.Context) (db.Transaction, error) { return nil, f.err }

func TestNewCanonicalWritersWiresGenericRulePackWriters(t *testing.T) {
	t.Parallel()

	searchKey, err := search.DialectForBackend("neo4j")
	if err != nil {
		t.Fatalf("DialectForBackend(neo4j) error = %v", err)
	}
	rec := &infraSearchKeyRecorder{}
	sentinel := errors.New("lock gate begin invoked")
	lockGate := graphowner.NewLockOnlyGate(failingBeginner{err: sentinel})
	writers := NewCanonicalWritersWithGates(rec, nil, 0, nil, lockGate, searchKey)
	if writers.GenericNode == nil || writers.GenericEdge == nil || writers.GenericNodeProperty == nil {
		t.Fatalf("generic writers = (%v, %v, %v), want all non-nil", writers.GenericNode, writers.GenericEdge, writers.GenericNodeProperty)
	}
	// Prove uid-keyed node_properties writes go through LockOnlyGate before
	// reaching the underlying Cypher executor.
	_, err = writers.GenericNodeProperty.WriteNodePropertiesCounted(
		context.Background(),
		generic.NodePropertyWriteSpec{
			Label:            "CloudResource",
			IdentityKeys:     []string{"uid"},
			Properties:       []string{"ec2_block_device_kms_state"},
			ProvenancePrefix: "ec2_block_device_kms_",
		},
		[]map[string]any{{"uid": "cloud:aws:ec2:i-1", "ec2_block_device_kms_state": "encrypted"}},
		generic.Provenance{ScopeID: "s1", GenerationID: "g1", EvidenceSource: "rulepack/ec2_block_device_kms_posture"},
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("WriteNodePropertiesCounted error = %v, want %v (LockOnlyGate must wrap uid-keyed GenericNodeProperty writes)", err, sentinel)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("cypher executor called %d times despite lock failure, want 0", len(rec.calls))
	}
}
