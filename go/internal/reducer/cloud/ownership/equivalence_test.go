// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"reflect"
	"testing"
)

var (
	_ = Correlate
	_ = LambdaFunctionName
	_ = LambdaDeployTargetLookupNames
	_ = IndexLambdaDeployTargets
	_ = ExpectedECRRegistryHost
	_ = ParseImageRef
	_ = IsThirdPartyHost
	_ = IsAllowedPrivateECRImage
	_ = ExtractTargetResources
	_ = BuildGraphEvidenceRequest
	_ = DomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ParsedImageRef", want: reflect.TypeOf((*ParsedImageRef)(nil)).Elem()},
		{name: "Neo4jEvidenceReader", want: reflect.TypeOf((*Neo4jEvidenceReader)(nil)).Elem()},
		{name: "GraphQueryRunner", want: reflect.TypeOf((*GraphQueryRunner)(nil)).Elem()},
		{name: "EdgeMetricKey", want: reflect.TypeOf((*EdgeMetricKey)(nil)).Elem()},
		{name: "DerivedOwnershipWriteResult", want: reflect.TypeOf((*DerivedOwnershipWriteResult)(nil)).Elem()},
		{name: "EdgeWriter", want: reflect.TypeOf((*EdgeWriter)(nil)).Elem()},
		{name: "WorkflowImageLookup", want: reflect.TypeOf((*WorkflowImageLookup)(nil)).Elem()},
		{name: "WorkflowDeployTargetLookup", want: reflect.TypeOf((*WorkflowDeployTargetLookup)(nil)).Elem()},
		{name: "GraphEvidenceRequest", want: reflect.TypeOf((*GraphEvidenceRequest)(nil)).Elem()},
		{name: "IaCMatchKey", want: reflect.TypeOf((*IaCMatchKey)(nil)).Elem()},
		{name: "LambdaImageBuiltFrom", want: reflect.TypeOf((*LambdaImageBuiltFrom)(nil)).Elem()},
		{name: "IaCDeclaration", want: reflect.TypeOf((*IaCDeclaration)(nil)).Elem()},
		{name: "GitOpsImageBridge", want: reflect.TypeOf((*GitOpsImageBridge)(nil)).Elem()},
		{name: "GitOpsRepoProfile", want: reflect.TypeOf((*GitOpsRepoProfile)(nil)).Elem()},
		{name: "GraphEvidenceTruncation", want: reflect.TypeOf((*GraphEvidenceTruncation)(nil)).Elem()},
		{name: "GraphEvidenceSnapshot", want: reflect.TypeOf((*GraphEvidenceSnapshot)(nil)).Elem()},
		{name: "GraphEvidenceReader", want: reflect.TypeOf((*GraphEvidenceReader)(nil)).Elem()},
		{name: "Handler", want: reflect.TypeOf((*Handler)(nil)).Elem()},
		{name: "MatchBasis", want: reflect.TypeOf((*MatchBasis)(nil)).Elem()},
		{name: "OwnershipOutcome", want: reflect.TypeOf((*OwnershipOutcome)(nil)).Elem()},
		{name: "NegativeRejectionReason", want: reflect.TypeOf((*NegativeRejectionReason)(nil)).Elem()},
		{name: "TargetResource", want: reflect.TypeOf((*TargetResource)(nil)).Elem()},
		{name: "Decision", want: reflect.TypeOf((*Decision)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EvidenceSource,
		SourceConfidenceDerived,
		ProvenanceTierDerivedOwnership,
		ResourceTypeECRRepository,
		ResourceTypeLambdaFunction,
		SourceLabelCloudResource,
		SourceLabelOCIRegistryRepository,
		CloudResourceOwnershipNodesNotReadyFailureClass,
		MatchBasisWorkflowECRBuildPushTarget,
		MatchBasisOCIRepoExactBuiltFrom,
		MatchBasisLambdaImageExactBuiltFrom,
		MatchBasisLambdaECRImageRepoOwner,
		MatchBasisWorkflowLambdaDeployTarget,
		MatchBasisIaCResourceDeclarationExact,
		MatchBasisGitOpsWorkloadImageBridge,
		OutcomeEvaluated,
		OutcomeAdmitted,
		OutcomeAmbiguous,
		OutcomeUnresolved,
		OutcomeRejectedNegative,
		OutcomeEndpointMissing,
		OutcomeRetracted,
		RejectionReasonThirdPartyOrCrossAccountImage,
		RejectionReasonSharedGitOpsRepo,
		RejectionReasonLookupTruncated,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
