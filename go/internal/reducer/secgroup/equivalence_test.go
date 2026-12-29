// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"reflect"
	"testing"
)

var (
	_ = VPCLateralReachabilityEvidenceSource
	_ = ExtractVPCLateralReachabilityRows
	_ = CidrMaterializationDomainDefinition
	_ = ExtractSecurityGroupEndpointRows
	_ = ExtractSecurityGroupReachability
	_ = SecurityGroupReachabilityEvidenceSource
	_ = ReachabilityMaterializationDomainDefinition
	_ = RuleMaterializationDomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "VPCLateralReachabilityWriter", want: reflect.TypeOf((*VPCLateralReachabilityWriter)(nil)).Elem()},
		{name: "VPCLateralReachabilityResult", want: reflect.TypeOf((*VPCLateralReachabilityResult)(nil)).Elem()},
		{name: "SecurityGroupEndpointNodeWriter", want: reflect.TypeOf((*SecurityGroupEndpointNodeWriter)(nil)).Elem()},
		{name: "SecurityGroupCidrMaterializationHandler", want: reflect.TypeOf((*SecurityGroupCidrMaterializationHandler)(nil)).Elem()},
		{name: "SecurityGroupReachabilityResult", want: reflect.TypeOf((*SecurityGroupReachabilityResult)(nil)).Elem()},
		{name: "SecurityGroupReachabilityWriter", want: reflect.TypeOf((*SecurityGroupReachabilityWriter)(nil)).Elem()},
		{name: "SecurityGroupReachabilityMaterializationHandler", want: reflect.TypeOf((*SecurityGroupReachabilityMaterializationHandler)(nil)).Elem()},
		{name: "SecurityGroupRuleNodeWriter", want: reflect.TypeOf((*SecurityGroupRuleNodeWriter)(nil)).Elem()},
		{name: "SecurityGroupRuleMaterializationHandler", want: reflect.TypeOf((*SecurityGroupRuleMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		SecurityGroupReachabilityNodesNotReadyFailureClass,
		AWSHandleBinding,
		EC2InstancePostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
