// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCloudEdgeWriterGroupsSortsBatchesAndDispatches(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	w := NewCloudEdgeWriter(NewGenericEdgeWriter(exec, 2), CloudEdgeWriterConfig{
		Provider:    "gcp",
		Phase:       "gcp_cloud_resource_edge",
		EntityLabel: "GCP_RELATIONSHIP",
		TypePrefix:  "GCP_",
	})

	rows := []map[string]any{
		{"source_uid": "s1", "target_uid": "t1", "relationship_type": "Z_REL", "target_type": "disk", "support_state": "supported", "resolution_mode": "frn"},
		{"source_uid": "s2", "target_uid": "t2", "relationship_type": "A_REL", "target_type": "net", "support_state": "supported", "resolution_mode": "frn"},
		{"source_uid": "s3", "target_uid": "t3", "relationship_type": "A_REL", "target_type": "net", "support_state": "supported", "resolution_mode": "frn"},
		{"source_uid": "s4", "target_uid": "t4", "relationship_type": "A_REL", "target_type": "net", "support_state": "supported", "resolution_mode": "frn"},
	}

	if err := w.Write(context.Background(), CloudResourceSupportedEdgeUpsertCypherFormat, rows, "scope-1", "gen-1", "reducer/gcp-relationships"); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 3 {
		t.Fatalf("groupCalls = %d groups, %d stmts; want 1 group with 3 stmts (2 A_REL + 1 Z_REL)", len(exec.groupCalls), len(exec.groupCalls[0]))
	}
	if !strings.Contains(exec.groupCalls[0][0].Cypher, "MERGE (source)-[rel:GCP_A_REL]->(target)") {
		t.Fatalf("first stmt cypher = %s, want GCP_A_REL sorted first", exec.groupCalls[0][0].Cypher)
	}
	if !strings.Contains(exec.groupCalls[0][2].Cypher, "MERGE (source)-[rel:GCP_Z_REL]->(target)") {
		t.Fatalf("last stmt cypher = %s, want GCP_Z_REL sorted last", exec.groupCalls[0][2].Cypher)
	}

	// Retracts must always run sequentially via Execute, never ExecuteGroup.
	if err := w.Retract(context.Background(), []string{"scope-1"}, "gen-1", "reducer/gcp-relationships"); err != nil {
		t.Fatalf("Retract() error = %v", err)
	}
	if err := w.RetractByUIDs(context.Background(), []string{"s1", "s2"}, []string{"scope-1"}, "reducer/gcp-relationships"); err != nil {
		t.Fatalf("RetractByUIDs() error = %v", err)
	}
	if len(exec.executeCalls) != 2 || len(exec.groupCalls) != 1 {
		t.Fatalf("retract dispatch = %d Execute / %d ExecuteGroup, want 2 / 1", len(exec.executeCalls), len(exec.groupCalls))
	}
}

func TestCloudEdgeWriterFailsClosedOnNilExecutorAndErrors(t *testing.T) {
	t.Parallel()

	var nilReceiver *CloudEdgeWriter
	if err := nilReceiver.Write(context.Background(), CloudResourceEdgeUpsertCypherFormat, []map[string]any{{"relationship_type": "REL"}}, "s", "g", "src"); err == nil {
		t.Fatal("(*CloudEdgeWriter)(nil).Write() error = nil, want error")
	}
	if err := nilReceiver.Retract(context.Background(), []string{"s"}, "g", "src"); err == nil {
		t.Fatal("(*CloudEdgeWriter)(nil).Retract() error = nil, want error")
	}
	if err := nilReceiver.RetractByUIDs(context.Background(), []string{"u1"}, []string{"s"}, "src"); err == nil {
		t.Fatal("(*CloudEdgeWriter)(nil).RetractByUIDs() error = nil, want error")
	}

	nilWriter := NewCloudEdgeWriter(NewGenericEdgeWriter(nil, 0), CloudEdgeWriterConfig{
		Provider:   "aws",
		TypePrefix: "AWS_",
	})
	if err := nilWriter.Write(context.Background(), CloudResourceEdgeUpsertCypherFormat, []map[string]any{{"relationship_type": "REL"}}, "s", "g", "src"); err == nil {
		t.Fatal("Write(nil executor) error = nil, want error")
	}
	if err := nilWriter.Retract(context.Background(), []string{"s"}, "g", "src"); err == nil {
		t.Fatal("Retract(nil executor) error = nil, want error")
	}
	if err := nilWriter.RetractByUIDs(context.Background(), []string{"u1"}, []string{"s"}, "src"); err == nil {
		t.Fatal("RetractByUIDs(nil executor) error = nil, want error")
	}

	boom := errors.New("retract boom")
	failWriter := NewCloudEdgeWriter(NewGenericEdgeWriter(&recordingExecutor{err: boom}, 0), CloudEdgeWriterConfig{
		Provider:   "aws",
		TypePrefix: "AWS_",
	})
	if err := failWriter.RetractByUIDs(context.Background(), []string{"u1"}, []string{"s"}, "src"); !errors.Is(err, boom) {
		t.Fatalf("RetractByUIDs error = %v, want %v", err, boom)
	}
}
