// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"reflect"
	"testing"
)

var (
	_ = EC2InternetExposureMaterializationDomainDefinition
	_ = ExtractEC2InternetExposureRows
	_ = ExposureTierRank
	_ = HigherExposureTier
	_ = NormalizeOpenInternetPorts
	_ = DeriveEC2ExposureTier
	_ = HasLiveEC2InstancePosture
	_ = ExtractIndirectExposureFromMixed
	_ = ExtractIndirectExposureWithCrossScope
	_ = CommitIndirectExposure
	_ = ExtractIndirectExposureRows
	_ = DeriveLambdaExposure
	_ = WithPostureExposureProjection
	_ = S3InternetExposureMaterializationDomainDefinition
	_ = ExtractS3InternetExposureRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "EC2InternetExposureNodeWriter", want: reflect.TypeOf((*EC2InternetExposureNodeWriter)(nil)).Elem()},
		{name: "EC2InternetExposureMaterializationHandler", want: reflect.TypeOf((*EC2InternetExposureMaterializationHandler)(nil)).Elem()},
		{name: "ExposureTier", want: reflect.TypeOf((*ExposureTier)(nil)).Elem()},
		{name: "ExposureAssessment", want: reflect.TypeOf((*ExposureAssessment)(nil)).Elem()},
		{name: "EC2ExposureTierInput", want: reflect.TypeOf((*EC2ExposureTierInput)(nil)).Elem()},
		{name: "IndirectExposureWriter", want: reflect.TypeOf((*IndirectExposureWriter)(nil)).Elem()},
		{name: "IndirectExposureInput", want: reflect.TypeOf((*IndirectExposureInput)(nil)).Elem()},
		{name: "IndirectExposureResult", want: reflect.TypeOf((*IndirectExposureResult)(nil)).Elem()},
		{name: "CrossScopeIndirectExposureInput", want: reflect.TypeOf((*CrossScopeIndirectExposureInput)(nil)).Elem()},
		{name: "LambdaTriggerKind", want: reflect.TypeOf((*LambdaTriggerKind)(nil)).Elem()},
		{name: "LambdaTrigger", want: reflect.TypeOf((*LambdaTrigger)(nil)).Elem()},
		{name: "LambdaExposureInput", want: reflect.TypeOf((*LambdaExposureInput)(nil)).Elem()},
		{name: "GraphQueryRunner", want: reflect.TypeOf((*GraphQueryRunner)(nil)).Elem()},
		{name: "PostureExposureStore", want: reflect.TypeOf((*PostureExposureStore)(nil)).Elem()},
		{name: "PostureExposureProjector", want: reflect.TypeOf((*PostureExposureProjector)(nil)).Elem()},
		{name: "GraphPostureExposureProjector", want: reflect.TypeOf((*GraphPostureExposureProjector)(nil)).Elem()},
		{name: "S3InternetExposureNodeWriter", want: reflect.TypeOf((*S3InternetExposureNodeWriter)(nil)).Elem()},
		{name: "S3InternetExposureMaterializationHandler", want: reflect.TypeOf((*S3InternetExposureMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EC2InternetExposureNodesNotReadyFailureClass,
		ExposureTierPublicDirectReachable,
		ExposureTierPublicViaLBReachable,
		ExposureTierPublicViaLB,
		ExposureTierPublicIPNotOpen,
		ExposureTierPrivate,
		ExposureTierUnusedInRuntime,
		IndirectExposureEvidenceSource,
		IndirectExposureStateExposed,
		IndirectExposureStateNotExposed,
		IndirectExposureStateUnknown,
		ExposureModeALBTarget,
		ExposureModeNLBTarget,
		ExposureModeCloudFrontOrigin,
		ExposureModeAPIGWLambda,
		ExposureModeAPIGWVPCLink,
		WAFPostureProtectedL7,
		WAFPostureWAFNoL7Rules,
		WAFPostureNoWAF,
		WAFPostureUnknown,
		LambdaTriggerAPIGatewayREST,
		LambdaTriggerAPIGatewayHTTP,
		LambdaTriggerFunctionURL,
		LambdaTriggerCloudFront,
		LambdaTriggerALB,
		S3InternetExposureNodesNotReadyFailureClass,
		AWSHandleBinding,
		EC2InstancePostureHandleBinding,
		S3BucketPostureHandleBinding,
		CloudflareWAFRulesetHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
