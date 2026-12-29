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
	for name, v := range consts {
		if v == "" {
			t.Fatalf("%s must not be empty", name)
		}
	}
	if got := AWSRelationshipEvidenceSource(); got == "" {
		t.Fatalf("AWSRelationshipEvidenceSource must not be empty")
	}
	if got := GCPRelationshipEvidenceSource(); got == "" {
		t.Fatalf("GCPRelationshipEvidenceSource must not be empty")
	}
	if got := AzureRelationshipEvidenceSource(); got == "" {
		t.Fatalf("AzureRelationshipEvidenceSource must not be empty")
	}
	if AWSRelationshipEvidenceSource() == GCPRelationshipEvidenceSource() {
		t.Fatalf("AWS and GCP evidence sources must differ")
	}
}
