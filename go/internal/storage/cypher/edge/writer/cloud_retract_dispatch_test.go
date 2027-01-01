// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

// No-group dispatch guards for the C-14 #4367 cloud-correlation retract fix.
//
// Each writer's Retract* method routes through its dispatchRetract helper
// (sequential Execute, never ExecuteGroup).
//
// These guards use sqlSequentialRecordingExecutor (sql_retract_test.go),
// which implements GroupExecutor and records group calls, so a
// revert to the grouped dispatch() fails here. The writers' other retract
// unit tests use the plain recordingExecutor, which does NOT implement
// GroupExecutor — under it the grouped dispatch takes its sequential fallback
// and produces identical Execute calls, so those tests cannot detect a
// revert. They mirror
// TestEdgeWriterRetractEdgesSQLRelationshipRunsPerLabelStatementsSequentially.

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	k8scorr "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/kubernetes/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// assertSingleSequentialRetract asserts the executor saw zero ExecuteGroup
// calls and exactly one sequential Execute call whose Cypher contains every
// expected fragment.
func assertSingleSequentialRetract(t *testing.T, executor *sqlSequentialRecordingExecutor, wantFragments ...string) {
	t.Helper()
	if got := len(executor.groupCalls); got != 0 {
		t.Fatalf("ExecuteGroup calls = %d, want 0 (grouped DELETEs under-apply on NornicDB v1.1.11)", got)
	}
	if got := len(executor.calls); got != 1 {
		t.Fatalf("Execute calls = %d, want 1 sequential retract statement", got)
	}
	cypher := executor.calls[0].Cypher
	for _, want := range wantFragments {
		if !strings.Contains(cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, cypher)
		}
	}
}

func TestKubernetesCorrelationEdgeWriterRetractNeverGroups(t *testing.T) {
	t.Parallel()

	executor := &sqlSequentialRecordingExecutor{}
	writer := k8scorr.NewKubernetesCorrelationEdgeWriter(executor, 0)
	if err := writer.RetractKubernetesCorrelationEdges(
		context.Background(), []string{"scope-1"}, "gen-1", "reducer/kubernetes-correlation",
	); err != nil {
		t.Fatalf("RetractKubernetesCorrelationEdges returned error: %v", err)
	}
	assertSingleSequentialRetract(t, executor,
		"MATCH (w:KubernetesWorkload)-[rel:RUNS_IMAGE]->()",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	)
}

func TestGenericEdgeWriterCloudRetractNeverGroups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		edgeType       string
		targetLabel    string
		evidenceSource string
		wantMatch      string
	}{
		{
			name:           "s3_logs_to",
			edgeType:       string(edgetype.LogsTo),
			targetLabel:    "CloudResource",
			evidenceSource: "reducer/s3-logs-to",
			wantMatch:      "MATCH (source:CloudResource)-[rel:LOGS_TO]->(:CloudResource)",
		},
		{
			name:           "s3_external_principal_grant",
			edgeType:       string(edgetype.GrantsAccessTo),
			targetLabel:    "ExternalPrincipal",
			evidenceSource: "reducer/s3-external-principal-grant",
			wantMatch:      "MATCH (source:CloudResource)-[rel:GRANTS_ACCESS_TO]->(:ExternalPrincipal)",
		},
		{
			name:           "iam_instance_profile_role",
			edgeType:       string(edgetype.HasRole),
			targetLabel:    "CloudResource",
			evidenceSource: "reducer/iam-instance-profile-role",
			wantMatch:      "MATCH (source:CloudResource)-[rel:HAS_ROLE]->(:CloudResource)",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			executor := &sqlSequentialRecordingExecutor{}
			writer := generic.NewGenericEdgeWriter(executor, 0)
			if err := writer.RetractEdges(context.Background(), generic.EdgeRetractSpec{
				SourceLabel:    "CloudResource",
				TargetLabel:    tc.targetLabel,
				EdgeTypes:      []string{tc.edgeType},
				ScopeIDs:       []string{"scope-1"},
				GenerationID:   "gen-1",
				EvidenceSource: tc.evidenceSource,
			}); err != nil {
				t.Fatalf("RetractEdges(%s) returned error: %v", tc.name, err)
			}
			assertSingleSequentialRetract(t, executor,
				tc.wantMatch,
				"rel.scope_id IN $scope_ids",
				"rel.evidence_source = $evidence_source",
				"DELETE rel",
			)
		})
	}
}
