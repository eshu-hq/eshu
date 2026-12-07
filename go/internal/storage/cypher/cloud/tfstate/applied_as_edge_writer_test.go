// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingGroupExecutor struct {
	execCalls       []sourcecypher.Statement
	groupCalls      [][]sourcecypher.Statement
	execErr         error
	groupErr        error
	calledExecute   bool
	calledExecGroup bool
}

func (r *recordingGroupExecutor) Execute(_ context.Context, statement sourcecypher.Statement) error {
	r.calledExecute = true
	r.execCalls = append(r.execCalls, statement)
	return r.execErr
}

func (r *recordingGroupExecutor) ExecuteGroup(_ context.Context, statements []sourcecypher.Statement) error {
	r.calledExecGroup = true
	r.groupCalls = append(r.groupCalls, statements)
	return r.groupErr
}

func sampleAppliedAsRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"source_uid":        "tfstate-res-" + string(rune('a'+i)),
			"target_uid":        "cloud-res-" + string(rune('a'+i)),
			"relationship_type": "APPLIED_AS",
			"resolution_mode":   "arn_exact",
			"resource_type":     "aws_s3_bucket",
		})
	}
	return rows
}

func TestAppliedAsEdgeWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewAppliedAsEdgeWriter(exec, 0)
	if err := writer.WriteAppliedAsEdges(context.Background(), nil, "scope-1", "gen-1", EvidenceSource); err != nil {
		t.Fatalf("WriteAppliedAsEdges(nil) error = %v", err)
	}
	if exec.calledExecute || exec.calledExecGroup {
		t.Fatalf("expected zero executor calls on empty rows")
	}
}

func TestAppliedAsEdgeWriterUsesTwoMatchMergeWithoutNodeFabrication(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewAppliedAsEdgeWriter(exec, 0)
	if err := writer.WriteAppliedAsEdges(context.Background(), sampleAppliedAsRows(1), "scope-1", "gen-1", EvidenceSource); err != nil {
		t.Fatalf("WriteAppliedAsEdges() error = %v", err)
	}
	if !exec.calledExecGroup || len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("expected 1 grouped statement call, got execGroup=%v len=%d", exec.calledExecGroup, len(exec.groupCalls))
	}
	stmt := exec.groupCalls[0][0]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:TerraformStateResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:APPLIED_AS]->(target)",
		"rel.scope_id = row.scope_id",
		"rel.generation_id = row.generation_id",
		"rel.evidence_source = row.evidence_source",
		"rel.resolution_mode = row.resolution_mode",
		"rel.resource_type = row.resource_type",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("Cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	rows := stmt.Parameters["rows"].([]map[string]any)
	if got := rows[0]["scope_id"]; got != "scope-1" {
		t.Fatalf("row.scope_id = %v, want scope-1", got)
	}
	if got := rows[0]["generation_id"]; got != "gen-1" {
		t.Fatalf("row.generation_id = %v, want gen-1", got)
	}
	if got := rows[0]["evidence_source"]; got != EvidenceSource {
		t.Fatalf("row.evidence_source = %v, want %q", got, EvidenceSource)
	}
}

func TestAppliedAsEdgeWriterRejectsForeignRelationshipTypeAndMode(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewAppliedAsEdgeWriter(exec, 0)

	err := writer.WriteAppliedAsEdges(context.Background(), []map[string]any{{
		"source_uid":        "s",
		"target_uid":        "t",
		"relationship_type": "MANAGES",
		"resolution_mode":   "arn_exact",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("expected error for foreign relationship_type")
	}

	err = writer.WriteAppliedAsEdges(context.Background(), []map[string]any{{
		"source_uid":        "s",
		"target_uid":        "t",
		"relationship_type": "APPLIED_AS",
		"resolution_mode":   "tag_heuristic",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("expected error for foreign resolution_mode")
	}
}

// TestAppliedAsEdgeWriterRetractRoutesThroughAutocommitExecute proves
// RetractAppliedAsEdges uses sequential Execute even when the executor
// implements GroupExecutor (never ExecuteGroup).
func TestAppliedAsEdgeWriterRetractRoutesThroughAutocommitExecute(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewAppliedAsEdgeWriter(exec, 0)

	if err := writer.RetractAppliedAsEdges(context.Background(), []string{"scope-1"}, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractAppliedAsEdges() error = %v", err)
	}
	if exec.calledExecGroup {
		t.Fatal("RetractAppliedAsEdges dispatched through ExecuteGroup; DELETE must use sequential Execute")
	}
	if !exec.calledExecute || len(exec.execCalls) != 1 {
		t.Fatalf("expected 1 Execute call, got %d", len(exec.execCalls))
	}
	cypher := exec.execCalls[0].Cypher
	for _, want := range []string{
		"MATCH (:TerraformStateResource)-[rel:APPLIED_AS]->(:CloudResource)",
		"WHERE rel.scope_id IN $scope_ids",
		"AND rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("retract Cypher missing %q:\n%s", want, cypher)
		}
	}
}
