// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"strings"
	"testing"

	reducerownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingGroupExecutor struct {
	execCalls  []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
}

func (r *recordingGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.execCalls = append(r.execCalls, stmt)
	return nil
}

func (r *recordingGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	cp := append([]sourcecypher.Statement(nil), stmts...)
	r.groupCalls = append(r.groupCalls, cp)
	return nil
}

type fakeReader struct {
	cloudUIDs map[string]struct{}
	ociUIDs   map[string]struct{}
	repoIDs   map[string]struct{}
	cloudDel  int64
	ociDel    int64
}

func (f fakeReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	switch {
	case strings.Contains(cypher, "MATCH (n:CloudResource"):
		return filterExisting(params["uids"].([]string), f.cloudUIDs), nil
	case strings.Contains(cypher, "MATCH (n:OciRegistryRepository"):
		return filterExisting(params["uids"].([]string), f.ociUIDs), nil
	case strings.Contains(cypher, "MATCH (r:Repository"):
		return filterExisting(params["ids"].([]string), f.repoIDs), nil
	case strings.Contains(cypher, "MATCH (:CloudResource)-[rel:DERIVED_OWNED_BY]"):
		return []map[string]any{{"edge_count": f.cloudDel}}, nil
	case strings.Contains(cypher, "MATCH (:OciRegistryRepository)-[rel:DERIVED_OWNED_BY]"):
		return []map[string]any{{"edge_count": f.ociDel}}, nil
	default:
		return nil, nil
	}
}

func filterExisting(candidates []string, existing map[string]struct{}) []map[string]any {
	out := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		if _, ok := existing[c]; ok {
			out = append(out, map[string]any{"existing_id": c})
		}
	}
	return out
}

func TestEdgeWriterUpsertsAndCountsEndpointMissing(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	reader := fakeReader{
		cloudUIDs: map[string]struct{}{"cr:ecr:1": {}},
		ociUIDs:   map[string]struct{}{"oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api": {}},
		repoIDs:   map[string]struct{}{"repo:api": {}},
	}
	writer := NewDerivedOwnershipEdgeWriter(exec, reader, 10)

	rows := []map[string]any{
		{
			"source_label":  SourceLabelCloudResource,
			"source_uid":    "cr:ecr:1",
			"repository_id": "repo:api",
			"match_basis":   "workflow_ecr_build_push_target",
			"match_key":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api",
			"confidence":    0.85,
			"resource_type": "aws_ecr_repository",
		},
		// Duplicate row must deduplicate cleanly without inflating admitted.
		{
			"source_label":  SourceLabelCloudResource,
			"source_uid":    "cr:ecr:1",
			"repository_id": "repo:api",
			"match_basis":   "workflow_ecr_build_push_target",
			"match_key":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api",
			"confidence":    0.85,
			"resource_type": "aws_ecr_repository",
		},
		{
			"source_label":  SourceLabelOCIRegistryRepository,
			"source_uid":    "oci-registry://123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api",
			"repository_id": "repo:api",
			"match_basis":   "workflow_ecr_build_push_target",
			"match_key":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api",
			"confidence":    0.85,
			"resource_type": "aws_ecr_repository",
		},
		// Missing target repository -> endpoint_missing.
		{
			"source_label":  SourceLabelCloudResource,
			"source_uid":    "cr:ecr:1",
			"repository_id": "repo:missing",
			"match_basis":   "workflow_ecr_build_push_target",
			"match_key":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api",
			"confidence":    0.85,
			"resource_type": "aws_ecr_repository",
		},
		// Missing source CloudResource -> endpoint_missing.
		{
			"source_label":  SourceLabelCloudResource,
			"source_uid":    "cr:ecr:missing",
			"repository_id": "repo:api",
			"match_basis":   "workflow_ecr_build_push_target",
			"match_key":     "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/missing",
			"confidence":    0.85,
			"resource_type": "aws_ecr_repository",
		},
	}

	res, err := writer.WriteDerivedOwnershipEdges(context.Background(), rows, "scope-aws-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteDerivedOwnershipEdges() error = %v", err)
	}
	if res.Admitted != 2 || res.EndpointMissing != 2 {
		t.Fatalf("WriteDerivedOwnershipEdges() = %+v, want Admitted=2 EndpointMissing=2", res)
	}
	wantKey := reducerownership.EdgeMetricKey{
		ResourceType: "aws_ecr_repository",
		MatchBasis:   "workflow_ecr_build_push_target",
	}
	if got := res.AdmittedByKey[wantKey]; got != 2 {
		t.Fatalf("AdmittedByKey[%+v] = %d, want 2", wantKey, got)
	}
	if got := res.MissingByKey[wantKey]; got != 2 {
		t.Fatalf("MissingByKey[%+v] = %d, want 2", wantKey, got)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("groupCalls = %d (stmts=%d), want 1 group with 2 statements (CloudResource + OciRegistryRepository)", len(exec.groupCalls), len(exec.groupCalls[0]))
	}
	for _, stmt := range exec.groupCalls[0] {
		writtenRows := stmt.Parameters["rows"].([]map[string]any)
		for _, r := range writtenRows {
			if r["source_confidence"] != SourceConfidenceDerived {
				t.Fatalf("source_confidence = %v, want %q", r["source_confidence"], SourceConfidenceDerived)
			}
			if r["provenance_tier"] != ProvenanceTierDerivedOwnership {
				t.Fatalf("provenance_tier = %v, want %q", r["provenance_tier"], ProvenanceTierDerivedOwnership)
			}
			if r["evidence_source"] != EvidenceSource {
				t.Fatalf("evidence_source = %v, want %q", r["evidence_source"], EvidenceSource)
			}
		}
	}
}

// TestEdgeWriterAdmitsWorkflowLambdaDeployTargetBasis pins the zip-Lambda
// deploy-target tier: the workflow_lambda_deploy_target basis is admitted and
// both derived-ownership upserts stamp the workflow evidence_refs that
// investigate_resource surfaces as build_repo file and line evidence.
func TestEdgeWriterAdmitsWorkflowLambdaDeployTargetBasis(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"cloud": UpsertDerivedOwnedByCloudResourceCypher,
		"oci":   UpsertDerivedOwnedByOCIRepositoryCypher,
	} {
		if !strings.Contains(query, "rel.evidence_refs = row.evidence_refs") {
			t.Fatalf("%s upsert missing evidence_refs stamp: %q", name, query)
		}
	}

	exec := &recordingGroupExecutor{}
	reader := fakeReader{
		cloudUIDs: map[string]struct{}{"cr:lambda:1": {}},
		repoIDs:   map[string]struct{}{"repo:fn": {}},
	}
	writer := NewDerivedOwnershipEdgeWriter(exec, reader, 10)
	res, err := writer.WriteDerivedOwnershipEdges(context.Background(), []map[string]any{
		{
			"source_label":  SourceLabelCloudResource,
			"source_uid":    "cr:lambda:1",
			"repository_id": "repo:fn",
			"match_basis":   "workflow_lambda_deploy_target",
			"match_key":     "acme-user-migration-lambda",
			"confidence":    0.7,
			"resource_type": "aws_lambda_function",
			"evidence_refs": []string{".github/workflows/deploy.yml:17"},
		},
	}, "scope-aws-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteDerivedOwnershipEdges() error = %v", err)
	}
	if res.Admitted != 1 {
		t.Fatalf("WriteDerivedOwnershipEdges() = %+v, want Admitted=1", res)
	}
}

func TestEdgeWriterRejectsUnknownMatchBasis(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewDerivedOwnershipEdgeWriter(exec, nil, 10)
	_, err := writer.WriteDerivedOwnershipEdges(context.Background(), []map[string]any{
		{
			"source_uid":    "cr:ecr:1",
			"repository_id": "repo:api",
			"match_basis":   "fuzzy_name_guess",
		},
	}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("WriteDerivedOwnershipEdges() accepted unknown match_basis, want error")
	}
}

func TestEdgeWriterRetractUsesSequentialAutocommitExecuteNeverGroup(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	reader := fakeReader{cloudDel: 3, ociDel: 2}
	writer := NewDerivedOwnershipEdgeWriter(exec, reader, 10)

	deleted, err := writer.RetractDerivedOwnershipEdges(context.Background(), []string{"scope-aws-1"}, "gen-2", EvidenceSource)
	if err != nil {
		t.Fatalf("RetractDerivedOwnershipEdges() error = %v", err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5", deleted)
	}
	if len(exec.groupCalls) != 0 {
		t.Fatalf("retract called ExecuteGroup %d times, want 0 (must use sequential autocommit Execute)", len(exec.groupCalls))
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("retract Execute calls = %d, want 2 (CloudResource + OciRegistryRepository)", len(exec.execCalls))
	}
	if exec.execCalls[0].Cypher != RetractDerivedOwnedByCloudResourceCypher {
		t.Fatalf("stmt[0].Cypher = %q, want CloudResource retract", exec.execCalls[0].Cypher)
	}
	if exec.execCalls[1].Cypher != RetractDerivedOwnedByOCIRepositoryCypher {
		t.Fatalf("stmt[1].Cypher = %q, want OciRegistryRepository retract", exec.execCalls[1].Cypher)
	}
}
