// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lateral

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	calls      []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
	errAtCall  error
}

func (r *recordingExecutor) Execute(_ context.Context, statement sourcecypher.Statement) error {
	r.calls = append(r.calls, statement)
	if r.errAtCall != nil {
		return r.errAtCall
	}
	return nil
}

func (r *recordingExecutor) ExecuteGroup(_ context.Context, statements []sourcecypher.Statement) error {
	r.groupCalls = append(r.groupCalls, statements)
	return nil
}

func lateralSampleRows() []map[string]any {
	return []map[string]any{{
		"source_uid":          "aws_ec2_instance:111122223333:us-east-1:i-src",
		"target_uid":          "aws_opensearch_domain:111122223333:us-east-1:os-1",
		"relationship_type":   "CAN_REACH_LATERALLY",
		"protocols":           []string{"tcp"},
		"port_ranges":         []string{"443"},
		"reachability_scope":  "vpc_peering",
		"via_sg_uids":         []string{"sg-src", "sg-dst"},
		"via_rule_uids":       []string{"sgr-egress", "sgr-ingress"},
		"via_network_uids":    []string{"vpc-1", "pcx-1", "vpc-2"},
		"target_auth_posture": "unauthenticated",
		"resolution_mode":     "sg_peering_topology",
		"confidence_tier":     "rule_evaluated",
		"source_fact_ids":     []string{"fact-1", "fact-2"},
	}}
}

func TestVPCLateralReachabilityWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewVPCLateralReachabilityWriter(executor, 0)

	if err := writer.WriteVPCLateralReachabilityEdges(context.Background(), nil, "scope-1", "gen-1", "reducer/vpc-lateral-reachability"); err != nil {
		t.Fatalf("WriteVPCLateralReachabilityEdges returned error: %v", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0", len(executor.calls))
	}
}

func TestVPCLateralReachabilityWriterUsesStaticMergeWithoutFabricatingNodes(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewVPCLateralReachabilityWriter(executor, 0)

	if err := writer.WriteVPCLateralReachabilityEdges(context.Background(), lateralSampleRows(), "scope-1", "gen-1", "reducer/vpc-lateral-reachability"); err != nil {
		t.Fatalf("WriteVPCLateralReachabilityEdges returned error: %v", err)
	}
	if len(executor.groupCalls) != 1 || len(executor.groupCalls[0]) != 1 {
		t.Fatalf("len(groupCalls) = %d, want 1 batch group", len(executor.groupCalls))
	}
	cypher := executor.groupCalls[0][0].Cypher
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:CloudResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:CAN_REACH_LATERALLY]->(target)",
		"rel.protocols = row.protocols",
		"rel.port_ranges = row.port_ranges",
		"rel.reachability_scope = row.reachability_scope",
		"rel.via_sg_uids = row.via_sg_uids",
		"rel.via_rule_uids = row.via_rule_uids",
		"rel.via_network_uids = row.via_network_uids",
		"rel.target_auth_posture = row.target_auth_posture",
		"rel.resolution_mode = row.resolution_mode",
		"rel.confidence_tier = row.confidence_tier",
		"rel.source_fact_ids = row.source_fact_ids",
		"rel.scope_id = row.scope_id",
		"rel.generation_id = row.generation_id",
		"rel.evidence_source = row.evidence_source",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "MERGE (source)-[rel:CAN_REACH_LATERALLY {") {
		t.Fatalf("MERGE must key only on (source, CAN_REACH_LATERALLY, target):\n%s", cypher)
	}
}

func TestVPCLateralReachabilityWriterRejectsForeignRelationshipType(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewVPCLateralReachabilityWriter(executor, 0)
	rows := lateralSampleRows()
	rows[0]["relationship_type"] = "OTHER"

	if err := writer.WriteVPCLateralReachabilityEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/vpc-lateral-reachability"); err == nil {
		t.Fatal("expected error for non-CAN_REACH_LATERALLY relationship_type")
	}
}

func TestVPCLateralReachabilityWriterRetractExecutesSequentially(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewVPCLateralReachabilityWriter(executor, 0)

	if err := writer.RetractVPCLateralReachabilityEdges(context.Background(), []string{"scope-1", "scope-2"}, "gen-1", "reducer/vpc-lateral-reachability"); err != nil {
		t.Fatalf("RetractVPCLateralReachabilityEdges error = %v", err)
	}
	if len(executor.groupCalls) != 0 {
		t.Fatalf("len(groupCalls) = %d, want 0 (retract must use sequential Execute)", len(executor.groupCalls))
	}
	if len(executor.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1 Execute call", len(executor.calls))
	}
	call := executor.calls[0]
	if !strings.Contains(call.Cypher, "MATCH (:CloudResource)-[rel:CAN_REACH_LATERALLY]->(:CloudResource)") {
		t.Fatalf("unexpected retract cypher:\n%s", call.Cypher)
	}
	if !strings.Contains(call.Cypher, "rel.scope_id IN $scope_ids") ||
		!strings.Contains(call.Cypher, "rel.evidence_source = $evidence_source") {
		t.Fatalf("retract cypher must scope to $scope_ids and evidence_source:\n%s", call.Cypher)
	}
}
