// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

import (
	"reflect"
	"testing"
)

var _ = RuntimeSharedIntentProducerDomainNames

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ImpactProducerState", want: reflect.TypeOf((*ImpactProducerState)(nil)).Elem()},
		{name: "ImpactProducerReadiness", want: reflect.TypeOf((*ImpactProducerReadiness)(nil)).Elem()},
		{name: "RuntimeProducerState", want: reflect.TypeOf((*RuntimeProducerState)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		DNSRecordNodesNotReadyFailureClass,
		CloudResourceOwnershipNodesNotReadyFailureClass,
		EC2BlockDeviceKMSPostureNodesNotReadyFailureClass,
		EC2InstanceIdentityNodesNotReadyFailureClass,
		EC2UsesProfileNodesNotReadyFailureClass,
		IAMEscalationNodesNotReadyFailureClass,
		IAMInstanceProfileRoleNodesNotReadyFailureClass,
		EC2InternetExposureNodesNotReadyFailureClass,
		S3InternetExposureNodesNotReadyFailureClass,
		KubernetesTopologyNodesNotReadyFailureClass,
		KubernetesCorrelationNodesNotReadyFailureClass,
		ObservabilityCoverageNodesNotReadyFailureClass,
		RDSPostureNodesNotReadyFailureClass,
		S3ExternalPrincipalGrantNodesNotReadyFailureClass,
		S3LogsToNodesNotReadyFailureClass,
		SecurityGroupReachabilityNodesNotReadyFailureClass,
		WorkloadCloudRelationshipInstancesNotReadyFailureClass,
		IAMCanAssumeNodesNotReadyFailureClass,
		IAMCanPerformNodesNotReadyFailureClass,
		IAMCanPerformTargetNotReadyFailureClass,
		RulePackNodesNotReadyFailureClass,
		ImpactNotReadyFailureClass,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
	if RulePackNodesNotReadyFailureClass != "rule_pack_nodes_not_ready" {
		t.Errorf("RulePackNodesNotReadyFailureClass = %q, want rule_pack_nodes_not_ready", RulePackNodesNotReadyFailureClass)
	}
}
