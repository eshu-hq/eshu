// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestCrossStackEdgeWriterWritesAllFourEdgeTypesDeterministically(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewCrossStackEdgeWriter(exec, 100)
	ctx := context.Background()

	if err := writer.WriteAppliedFromModuleEdges(ctx, []map[string]any{
		{
			"source_uid":      "tsr-b",
			"target_uid":      "mod-2",
			"module_address":  "module.b",
			"module_source":   "git::https://example.com/b.git",
			"resolution_mode": "module_source_exact",
		},
		{
			"source_uid":      "tsr-a",
			"target_uid":      "mod-1",
			"module_address":  "module.a",
			"module_source":   "terraform-aws-modules/autoscaling/aws",
			"resolution_mode": "module_address_exact",
		},
		{
			"source_uid":      "tsr-a",
			"target_uid":      "mod-1",
			"module_address":  "module.a",
			"module_source":   "terraform-aws-modules/autoscaling/aws",
			"resolution_mode": "module_address_exact",
		},
	}, "aws:111:us-east-1", "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("WriteAppliedFromModuleEdges() error = %v", err)
	}

	if err := writer.WriteReadsRemoteStateEdges(ctx, []map[string]any{
		{
			"source_uid":      "tsr-rs-1",
			"target_uid":      "tb-net",
			"backend_kind":    "s3",
			"locator_hash":    "hash-net",
			"output_names":    []string{"subnet_ids", "vpc_id"},
			"resolution_mode": "locator_hash_exact",
		},
	}, "aws:111:us-east-1", "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("WriteReadsRemoteStateEdges() error = %v", err)
	}

	if err := writer.WriteReadsCloudResourceEdges(ctx, []map[string]any{
		{
			"source_uid":       "tsr-data-tg",
			"target_uid":       "cr-tg",
			"data_source_type": "aws_lb_target_group",
			"resolution_mode":  "arn_exact",
		},
	}, "aws:111:us-east-1", "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("WriteReadsCloudResourceEdges() error = %v", err)
	}

	if err := writer.WriteTagCorrelatedWithEdges(ctx, []map[string]any{
		{
			"source_uid":               "tsr-tag-1",
			"target_uid":               "cr-asg-1",
			"matched_tag_keys":         []string{"service", "terraform_stack"},
			"normalized_tag_signature": "service=web|terraform_stack=app",
			"match_cardinality":        "unique",
			"confidence":               0.75,
			"resolution_mode":          "normalized_tag_multi_key",
		},
	}, "aws:111:us-east-1", "gen-1", EvidenceSourceTagCorrelation); err != nil {
		t.Fatalf("WriteTagCorrelatedWithEdges() error = %v", err)
	}

	if len(exec.groupCalls) != 4 {
		t.Fatalf("len(groupCalls) = %d, want 4", len(exec.groupCalls))
	}

	modRows := exec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(modRows) != 2 || modRows[0]["source_uid"] != "tsr-a" {
		t.Fatalf("modRows = %#v, want 2 sorted deduped rows starting with tsr-a", modRows)
	}
	assertContainsAll(t, exec.groupCalls[0][0].Cypher,
		"MATCH (source:TerraformStateResource {uid: row.source_uid})",
		"MATCH (target:TerraformModule {uid: row.target_uid})",
		"MERGE (source)-[rel:APPLIED_FROM_MODULE]->(target)",
		"rel.provenance_tier = 'cross_stack_module'",
	)
	assertContainsAll(t, exec.groupCalls[1][0].Cypher,
		"MATCH (source:TerraformStateResource {uid: row.source_uid})",
		"MATCH (target:TerraformBackend {uid: row.target_uid})",
		"MERGE (source)-[rel:READS_REMOTE_STATE]->(target)",
		"rel.provenance_tier = 'cross_stack_remote_state'",
	)
	assertContainsAll(t, exec.groupCalls[2][0].Cypher,
		"MATCH (source:TerraformStateResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:READS_CLOUD_RESOURCE]->(target)",
		"rel.provenance_tier = 'data_source_read'",
	)
	assertContainsAll(t, exec.groupCalls[3][0].Cypher,
		"MATCH (source:TerraformStateResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:TAG_CORRELATED_WITH]->(target)",
		"rel.provenance_tier = 'tag_candidate'",
	)
}

func TestCrossStackEdgeWriterRejectsInvalidProvenanceOrConfidence(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewCrossStackEdgeWriter(exec, 100)
	ctx := context.Background()

	if err := writer.WriteAppliedFromModuleEdges(ctx, []map[string]any{{
		"source_uid": "tsr-1", "target_uid": "mod-1", "module_address": "module.app",
		"resolution_mode": "invalid_mode",
	}}, "s", "g", EvidenceSourceCrossStack); err == nil {
		t.Fatal("expected error for invalid module resolution_mode")
	}

	if err := writer.WriteReadsCloudResourceEdges(ctx, []map[string]any{{
		"source_uid": "tsr-1", "target_uid": "cr-1", "data_source_type": "aws_vpc",
		"resolution_mode": "arn_exact",
	}}, "s", "g", "reducer/tfstate-cloud"); err == nil {
		t.Fatal("expected error when reusing Phase 1 evidence_source")
	}

	if err := writer.WriteTagCorrelatedWithEdges(ctx, []map[string]any{{
		"source_uid": "tsr-1", "target_uid": "cr-1", "matched_tag_keys": []string{"service"},
		"normalized_tag_signature": "service=app", "match_cardinality": "unique",
		"confidence": 0.85, "resolution_mode": "normalized_tag_exact",
	}}, "s", "g", EvidenceSourceTagCorrelation); err == nil {
		t.Fatal("expected error when tag confidence >= 0.80")
	}
}

func TestCrossStackEdgeWriterRetractsUseSequentialExecute(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewCrossStackEdgeWriter(exec, 100)
	ctx := context.Background()

	if err := writer.RetractAppliedFromModuleEdges(ctx, []string{"aws:111:us-east-1"}, "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractAppliedFromModuleEdges() error = %v", err)
	}
	if err := writer.RetractReadsRemoteStateEdges(ctx, []string{"aws:111:us-east-1"}, "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractReadsRemoteStateEdges() error = %v", err)
	}
	if err := writer.RetractReadsCloudResourceEdges(ctx, []string{"aws:111:us-east-1"}, "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("RetractReadsCloudResourceEdges() error = %v", err)
	}
	if err := writer.RetractTagCorrelatedWithEdges(ctx, []string{"aws:111:us-east-1"}, "gen-1", EvidenceSourceTagCorrelation); err != nil {
		t.Fatalf("RetractTagCorrelatedWithEdges() error = %v", err)
	}

	if len(exec.groupCalls) != 0 || exec.calledExecGroup {
		t.Fatalf("len(groupCalls) = %d, want 0 (retracts must use sequential Execute)", len(exec.groupCalls))
	}
	if len(exec.execCalls) != 4 {
		t.Fatalf("len(execCalls) = %d, want 4", len(exec.execCalls))
	}
	expectedSources := []string{
		EvidenceSourceCrossStack,
		EvidenceSourceCrossStack,
		EvidenceSourceCrossStack,
		EvidenceSourceTagCorrelation,
	}
	expectedLabels := []string{
		EdgeLabelAppliedFromModule,
		EdgeLabelReadsRemoteState,
		EdgeLabelReadsCloudResource,
		EdgeLabelTagCorrelatedWith,
	}
	for i, stmt := range exec.execCalls {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Fatalf("stmt[%d].Operation = %q, want %q", i, stmt.Operation, sourcecypher.OperationCanonicalRetract)
		}
		assertContainsAll(t, stmt.Cypher,
			"WHERE rel.scope_id IN $scope_ids",
			"AND rel.evidence_source = $evidence_source",
			"DELETE rel",
		)
		scopeIDs, ok := stmt.Parameters["scope_ids"].([]string)
		if !ok || len(scopeIDs) != 1 || scopeIDs[0] != "aws:111:us-east-1" {
			t.Fatalf("stmt[%d].Parameters[scope_ids] = %#v, want [aws:111:us-east-1]", i, stmt.Parameters["scope_ids"])
		}
		if got := stmt.Parameters["evidence_source"]; got != expectedSources[i] {
			t.Fatalf("stmt[%d].Parameters[evidence_source] = %#v, want %q", i, got, expectedSources[i])
		}
		if got := stmt.Parameters[sourcecypher.StatementMetadataEntityLabelKey]; got != expectedLabels[i] {
			t.Fatalf("stmt[%d] entity_label = %#v, want %q", i, got, expectedLabels[i])
		}
		if got := stmt.Parameters[sourcecypher.StatementMetadataPhaseKey]; got != PhaseCrossStack {
			t.Fatalf("stmt[%d] phase = %#v, want %q", i, got, PhaseCrossStack)
		}
	}
}

func assertContainsAll(t *testing.T, got string, substrings ...string) {
	t.Helper()
	for _, s := range substrings {
		if !strings.Contains(got, s) {
			t.Fatalf("Cypher %q missing substring %q", got, s)
		}
	}
}
