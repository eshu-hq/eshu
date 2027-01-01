// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import "testing"

func TestRelationshipContractSurface(t *testing.T) {
	deduped := DedupeEvidenceFacts([]EvidenceFact{
		{RelationshipType: RelDeploysFrom, EvidenceKind: EvidenceKindTerraformRemoteState, SourceRepoID: "a", TargetRepoID: "b"},
		{RelationshipType: RelDeploysFrom, EvidenceKind: EvidenceKindTerraformRemoteState, SourceRepoID: "a", TargetRepoID: "b"},
	})
	if len(deduped) != 1 {
		t.Fatalf("DedupeEvidenceFacts len = %d, want 1", len(deduped))
	}
	if len(UnconditionalPayloadMarkers()) == 0 {
		t.Fatal("UnconditionalPayloadMarkers must be non-empty")
	}
	if id := ResolvedRelationshipID("gen-1", ResolvedRelationship{SourceRepoID: "a", TargetRepoID: "b", RelationshipType: RelDeploysFrom}); id == "" {
		t.Fatal("ResolvedRelationshipID must be non-empty")
	}
	if EvidenceKindCloudFormationTemplateURL != "CLOUDFORMATION_TEMPLATE_URL" {
		t.Fatalf("EvidenceKindCloudFormationTemplateURL = %q", EvidenceKindCloudFormationTemplateURL)
	}
	if EvidenceKindCloudFormationCrossStackImport != "CLOUDFORMATION_CROSS_STACK_IMPORT" {
		t.Fatalf("EvidenceKindCloudFormationCrossStackImport = %q", EvidenceKindCloudFormationCrossStackImport)
	}
	var packer PackerParseErrorStats
	if packer.HCL != 0 || packer.JSON != 0 {
		t.Fatalf("PackerParseErrorStats zero value = %+v, want both counters zero after raw-parse retirement", packer)
	}
}
