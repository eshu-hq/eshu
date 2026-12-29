// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"testing"
)

func TestLayer0SupplyContract(t *testing.T) {
	if FamilySBOMAttestation != "sbom_attestation_graph" {
		t.Fatalf("FamilySBOMAttestation = %q, want %q", FamilySBOMAttestation, "sbom_attestation_graph")
	}
	if FamilyCICD != "cicd_graph" {
		t.Fatalf("FamilyCICD = %q, want %q", FamilyCICD, "cicd_graph")
	}
	if FamilySecurityAlert != "security_alert_graph" {
		t.Fatalf("FamilySecurityAlert = %q, want %q", FamilySecurityAlert, "security_alert_graph")
	}
	if LabelSBOMDocument != "SBOMDocument" {
		t.Fatalf("LabelSBOMDocument = %q, want %q", LabelSBOMDocument, "SBOMDocument")
	}
	n := Node{ID: "n1"}
	if n.ID == "" {
		t.Fatalf("Node must carry ID")
	}
	e := Edge{Type: "CONTAINS", TargetKey: "b"}
	if e.Type == "" || e.TargetKey == "" {
		t.Fatalf("Edge must carry type and target")
	}
	w := Write{ScopeID: "s", GenerationID: "g", Family: FamilySBOMAttestation}
	if got := w.EvidenceSource(); got != "reducer/supply-chain-graph/sbom_attestation_graph" {
		t.Fatalf("Write.EvidenceSource = %q, want %q", got, "reducer/supply-chain-graph/sbom_attestation_graph")
	}
	f := Fence{GenerationID: "g1"}
	g := Fence{GenerationID: "g1"}
	if !f.Equal(g) {
		t.Fatalf("equal fences must report Equal")
	}
}
