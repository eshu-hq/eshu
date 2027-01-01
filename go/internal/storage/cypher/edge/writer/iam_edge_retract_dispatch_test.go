// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

// No-group dispatch guards for the C-14 #4367 IAM-edge retract backfill
// (CAN_ASSUME, CAN_ESCALATE_TO, CAN_PERFORM).
//
// IAMCanAssumeEdgeWriter, IAMEscalationEdgeWriter, and IAMCanPerformEdgeWriter
// each route their Retract* method through a dedicated sequential Execute
// helper rather than ExecuteGroup.
// dispatchRetract helper (sequential Execute, never ExecuteGroup).
//
// These guards use sqlSequentialRecordingExecutor (sql_retract_test.go),
// which implements GroupExecutor and records group calls, so a
// revert to the grouped dispatch() fails here. They mirror
// TestKubernetesCorrelationEdgeWriterRetractNeverGroups et al.
// (cloud_retract_dispatch_test.go).

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func TestIAMCanAssumeEdgeWriterRetractNeverGroups(t *testing.T) {
	t.Parallel()

	executor := &sqlSequentialRecordingExecutor{}
	writer := generic.NewGenericEdgeWriter(executor, 0)
	if err := writer.RetractEdges(context.Background(), generic.EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{"CAN_ASSUME"}, ScopeIDs: []string{"scope-1"},
		EvidenceSource: "reducer/iam-can-assume", RulePack: "iam_can_assume", GenerationID: "gen-1",
		// Mirrors the opted-in iam_can_assume rule pack Handler.
		AdoptLegacyUnpackedOwner: true,
	}); err != nil {
		t.Fatalf("RetractEdges CAN_ASSUME returned error: %v", err)
	}
	assertSingleSequentialRetract(t, executor,
		"MATCH (source:CloudResource)-[rel:CAN_ASSUME]->(:CloudResource)",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"coalesce(rel.rule_pack, $rule_pack) = $rule_pack",
		"DELETE rel",
	)
}

func TestIAMEscalationEdgeWriterRetractNeverGroups(t *testing.T) {
	t.Parallel()

	executor := &sqlSequentialRecordingExecutor{}
	writer := iam.NewIAMEscalationEdgeWriter(executor, 0)
	if err := writer.RetractIAMEscalationEdges(
		context.Background(), []string{"scope-1"}, "gen-1", "reducer/iam-escalation",
	); err != nil {
		t.Fatalf("RetractIAMEscalationEdges returned error: %v", err)
	}
	assertSingleSequentialRetract(t, executor,
		"MATCH (p:CloudResource)-[rel:CAN_ESCALATE_TO]->()",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	)
}

func TestIAMCanPerformEdgeWriterRetractNeverGroups(t *testing.T) {
	t.Parallel()

	executor := &sqlSequentialRecordingExecutor{}
	writer := iam.NewIAMCanPerformEdgeWriter(executor, 0)
	if err := writer.RetractIAMCanPerformEdges(
		context.Background(), []string{"scope-1"}, "gen-1", "reducer/iam-can-perform",
	); err != nil {
		t.Fatalf("RetractIAMCanPerformEdges returned error: %v", err)
	}
	assertSingleSequentialRetract(t, executor,
		"MATCH (p:CloudResource)-[rel:CAN_PERFORM]->()",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	)
}
