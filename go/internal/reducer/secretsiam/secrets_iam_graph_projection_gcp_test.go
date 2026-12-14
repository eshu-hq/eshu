// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func gcpExactChainPayload() map[string]any {
	return map[string]any{
		"scope_id": "scope-1", "generation_id": "gen-1", "confidence": "exact",
		"service_account_join_key": "sha256:sa", "workload_object_id": "workload-1",
		"gcp_service_account_fingerprint":        "sha256:gsa",
		"gcp_service_account_cloud_resource_uid": "cr-uid-gcp-sa",
		"gcp_service_account_assume_mode":        "workload_identity",
		"evidence_fact_ids":                      []string{"f1"},
	}
}

// TestExtractEmitsAssumesIAMRoleForGCPWorkloadIdentity proves a GCP
// Workload Identity chain promotes ServiceAccount -[:ASSUMES_IAM_ROLE]->
// the GCP service account CloudResource, with assume_mode workload_identity
// (#12263).
func TestExtractEmitsAssumesIAMRoleForGCPWorkloadIdentity(t *testing.T) {
	t.Parallel()
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{exactChainFact(gcpExactChainPayload())})
	if len(rows.AssumesIAMRoleEdges) != 1 {
		t.Fatalf("ASSUMES_IAM_ROLE edges = %+v, want 1", rows.AssumesIAMRoleEdges)
	}
	edge := rows.AssumesIAMRoleEdges[0]
	if edge["cloud_resource_uid"] != "cr-uid-gcp-sa" || edge["assume_mode"] != secretsIAMAssumeModeWorkloadIdentity || edge["service_account_uid"] != "sha256:sa" {
		t.Fatalf("edge = %+v", edge)
	}
}

// TestExtractGCPChainWithoutCloudResourceUIDWritesNoAssumesEdge proves the
// edge is never fabricated from the fingerprint alone.
func TestExtractGCPChainWithoutCloudResourceUIDWritesNoAssumesEdge(t *testing.T) {
	t.Parallel()
	payload := gcpExactChainPayload()
	delete(payload, "gcp_service_account_cloud_resource_uid")
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{exactChainFact(payload)})
	if len(rows.AssumesIAMRoleEdges) != 0 {
		t.Fatalf("ASSUMES_IAM_ROLE edges = %+v, want none", rows.AssumesIAMRoleEdges)
	}
	if rows.Tally.SkippedByReason[secretsIAMSkipIAMRoleUnresolved] != 1 {
		t.Fatalf("skips = %v, want the unresolved endpoint counted", rows.Tally.SkippedByReason)
	}
}

// TestExtractAWSChainKeepsItsAssumeMode proves an AWS chain is unchanged when
// it also carries no GCP fields.
func TestExtractAWSChainKeepsItsAssumeMode(t *testing.T) {
	t.Parallel()
	p := fullExactChainPayload()
	p["iam_role_cloud_resource_uid"] = "cr-uid-iam-role"
	p["iam_role_assume_mode"] = "web_identity"
	rows := ExtractSecretsIAMGraphRows([]facts.Envelope{exactChainFact(p)})
	if len(rows.AssumesIAMRoleEdges) != 1 || rows.AssumesIAMRoleEdges[0]["assume_mode"] != "web_identity" {
		t.Fatalf("edges = %+v", rows.AssumesIAMRoleEdges)
	}
}
