// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"testing"
)

func TestLayer0EvidenceContract(t *testing.T) {
	consts := map[string]string{
		"EvidenceSourceWorkloads":           EvidenceSourceWorkloads,
		"EvidenceSourceDocument":            EvidenceSourceDocument,
		"EvidenceSourceAlertRule":           EvidenceSourceAlertRule,
		"EvidenceSourceWorkItem":            EvidenceSourceWorkItem,
		"EvidenceSourceTracking":            EvidenceSourceTracking,
		"WorkItemEvidenceSource":            WorkItemEvidenceSource,
		"IncidentEvidenceSource":            IncidentEvidenceSource,
		"CrossRepoEvidenceSource":           CrossRepoEvidenceSource,
		"KubernetesNamespaceEvidenceSource": KubernetesNamespaceEvidenceSource,
	}
	want := map[string]string{
		"EvidenceSourceWorkloads":           "finalization/workloads",
		"EvidenceSourceDocument":            "reducer/documentation-document",
		"EvidenceSourceAlertRule":           "reducer/documentation-alert-rule",
		"EvidenceSourceWorkItem":            "reducer/documentation-work-item",
		"EvidenceSourceTracking":            "reducer/incident-work-item-tracking",
		"WorkItemEvidenceSource":            "reducer/work-item-graph",
		"IncidentEvidenceSource":            "reducer/incident-security-finding",
		"CrossRepoEvidenceSource":           "resolver/cross-repo",
		"KubernetesNamespaceEvidenceSource": "reducer/kubernetes-namespaces",
	}
	for name, v := range consts {
		if v != want[name] {
			t.Fatalf("%s = %q, want %q", name, v, want[name])
		}
	}
	if got := AWSRelationshipEvidenceSource(); got != "reducer/aws-relationships" {
		t.Fatalf("AWSRelationshipEvidenceSource = %q, want %q", got, "reducer/aws-relationships")
	}
	if got := GCPRelationshipEvidenceSource(); got != "reducer/gcp-relationships" {
		t.Fatalf("GCPRelationshipEvidenceSource = %q, want %q", got, "reducer/gcp-relationships")
	}
	if got := AzureRelationshipEvidenceSource(); got != "reducer/azure-relationships" {
		t.Fatalf("AzureRelationshipEvidenceSource = %q, want %q", got, "reducer/azure-relationships")
	}
	if AWSRelationshipEvidenceSource() == GCPRelationshipEvidenceSource() {
		t.Fatalf("AWS and GCP evidence sources must differ")
	}
}
