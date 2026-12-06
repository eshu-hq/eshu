// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type recordingProvenanceGraph struct {
	calls []struct {
		cypher string
		params map[string]any
	}
	responses []struct {
		contains string
		rows     []map[string]any
		err      error
	}
}

func (g *recordingProvenanceGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls = append(g.calls, struct {
		cypher string
		params map[string]any
	}{cypher: cypher, params: params})
	for _, r := range g.responses {
		if strings.Contains(cypher, r.contains) {
			return r.rows, r.err
		}
	}
	return nil, nil
}

type recordedCypherWrite struct {
	cypher string
	params map[string]any
}

type recordingCypherWriter struct {
	calls []recordedCypherWrite
	err   error
}

func (e *recordingCypherWriter) ExecuteCypher(_ context.Context, cypher string, params map[string]any) error {
	e.calls = append(e.calls, recordedCypherWrite{cypher: cypher, params: params})
	return e.err
}

func TestGraphProvenanceWorkloadLookupCombinesImageAppliedAndExistingEnvs(t *testing.T) {
	t.Parallel()

	graph := &recordingProvenanceGraph{
		responses: []struct {
			contains string
			rows     []map[string]any
			err      error
		}{
			{
				contains: "-[:RUNS_IMAGE]->",
				rows: []map[string]any{{
					"target_cloud_uid":   "svc-ecs-1",
					"res_workload_id":    "workload:repo-app:api",
					"res_workload_name":  "api",
					"res_workload_kind":  "service",
					"res_classification": "service",
					"res_repo_id":        "repo-app",
				}},
			},
			{
				contains: "-[:AWS_lambda_function_uses_image]->",
				rows: []map[string]any{{
					"target_cloud_uid":   "fn-lambda-1",
					"res_workload_id":    "workload:repo-fn:worker",
					"res_workload_name":  "worker",
					"res_workload_kind":  "service",
					"res_classification": "service",
					"res_repo_id":        "repo-fn",
				}},
			},
			{
				contains: "MATCHES_STATE",
				rows: []map[string]any{
					{
						"target_cloud_uid":       "svc-ecs-1",
						"res_workload_id":        "workload:repo-app:api",
						"res_workload_name":      "api",
						"res_workload_kind":      "service",
						"res_classification":     "service",
						"res_repo_id":            "repo-app",
						"res_config_environment": "prod",
					},
					{
						"target_cloud_uid":       "svc-ambig-2",
						"res_workload_id":        "workload:repo-a:svc",
						"res_workload_name":      "svc",
						"res_repo_id":            "repo-a",
						"res_config_environment": "staging",
					},
					{
						"target_cloud_uid":       "svc-ambig-2",
						"res_workload_id":        "workload:repo-b:svc",
						"res_workload_name":      "svc",
						"res_repo_id":            "repo-b",
						"res_config_environment": "prod",
					},
				},
			},
			{
				contains: "INSTANCE_OF",
				rows: []map[string]any{
					{"res_workload_id": "workload:repo-fn:worker", "res_environment": "prod"},
				},
			},
		},
	}

	lookup := GraphProvenanceWorkloadLookup{Graph: graph}
	got, err := lookup.LookupProvenanceWorkloads(context.Background(), []ProvenanceTarget{
		{CloudResourceUID: "svc-ecs-1", ImageAnchorUIDs: []string{"task-ecs-1"}},
		{CloudResourceUID: "fn-lambda-1", ImageAnchorUIDs: []string{"fn-lambda-1"}},
		{CloudResourceUID: "svc-ambig-2"},
	})
	if err != nil {
		t.Fatalf("LookupProvenanceWorkloads() error = %v", err)
	}
	if len(got["svc-ecs-1"]) != 1 {
		t.Fatalf("svc-ecs-1 candidates = %+v, want 1", got["svc-ecs-1"])
	}
	ecsCand := got["svc-ecs-1"][0]
	if ecsCand.Source != ProvenanceSourceImageAndApplied || ecsCand.ConfigEnvironment != "prod" {
		t.Fatalf("ecsCand = %+v, want Source=image_and_applied ConfigEnvironment=prod", ecsCand)
	}
	fnCand := got["fn-lambda-1"][0]
	if fnCand.Source != ProvenanceSourceImageBuiltFrom || !reflect.DeepEqual(fnCand.ExistingEnvironments, []string{"prod"}) {
		t.Fatalf("fnCand = %+v, want ExistingEnvironments=[prod]", fnCand)
	}
	if len(got["svc-ambig-2"]) != 2 {
		t.Fatalf("svc-ambig-2 candidates = %d, want 2 (deterministic ambiguity preserved)", len(got["svc-ambig-2"]))
	}
}

func TestGraphProvenanceWorkloadLookupFailsClosedOnError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("neo4j timeout")
	graph := &recordingProvenanceGraph{
		responses: []struct {
			contains string
			rows     []map[string]any
			err      error
		}{{contains: "MATCHES_STATE", err: wantErr}},
	}
	lookup := GraphProvenanceWorkloadLookup{Graph: graph}
	if _, err := lookup.LookupProvenanceWorkloads(context.Background(), []ProvenanceTarget{{CloudResourceUID: "cr-1"}}); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want wrapping %v", err, wantErr)
	}
}

func TestCypherProvenanceInstanceWriterWritesNodesAndRetractsSafely(t *testing.T) {
	t.Parallel()

	exec := &recordingCypherWriter{}
	writer := CypherProvenanceInstanceWriter{Executor: exec, BatchSize: 1}
	rows := []ProvenanceInstanceRow{
		{
			InstanceID:     "workload-instance:repo-app:api:prod",
			WorkloadID:     "workload:repo-app:api",
			WorkloadName:   "api",
			WorkloadKind:   "service",
			Classification: "service",
			Environment:    "prod",
			RepoID:         "repo-app",
			Provenance:     string(ProvenanceSourceImageBuiltFrom),
		},
		// Duplicate instance_id deduplicates deterministically.
		{
			InstanceID:  "workload-instance:repo-app:api:prod",
			WorkloadID:  "workload:repo-app:api",
			Environment: "prod",
		},
	}

	if err := writer.WriteWorkloadInstances(context.Background(), rows, "scope-aws-1", "gen-1", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("WriteWorkloadInstances() error = %v", err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("write calls = %d, want 2 (node MERGE + INSTANCE_OF MERGE)", len(exec.calls))
	}
	if !strings.Contains(exec.calls[0].cypher, "ON CREATE SET i.type") {
		t.Fatalf("node write must use ON CREATE SET to avoid clobbering existing WorkloadInstances:\n%s", exec.calls[0].cypher)
	}
	if !strings.Contains(exec.calls[1].cypher, "WHERE i.evidence_source = row.evidence_source") {
		t.Fatalf("INSTANCE_OF edge write must guard node ownership:\n%s", exec.calls[1].cypher)
	}

	if err := writer.RetractWorkloadInstances(context.Background(), []string{"scope-aws-1"}, "gen-2", ProvenanceEvidenceSource); err != nil {
		t.Fatalf("RetractWorkloadInstances() error = %v", err)
	}
	if len(exec.calls) != 3 {
		t.Fatalf("total calls = %d, want 3", len(exec.calls))
	}
	retractCall := exec.calls[2]
	if !strings.Contains(retractCall.cypher, "WHERE i.scope_id IN $scope_ids") ||
		!strings.Contains(retractCall.cypher, "AND i.evidence_source = $evidence_source") ||
		!strings.Contains(retractCall.cypher, "DETACH DELETE i") {
		t.Fatalf("retract cypher shape invalid:\n%s", retractCall.cypher)
	}
}
