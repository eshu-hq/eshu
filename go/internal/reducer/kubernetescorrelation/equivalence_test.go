// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"reflect"
	"testing"
)

var (
	_ = BuildKubernetesCorrelationDecisions
	_ = ExtractKubernetesCorrelationEdgeRows
	_ = KubernetesCorrelationMaterializationDomainDefinition
	_ = BuildSourceImageDigestJoinIndex
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "KubernetesCorrelationOutcome", want: reflect.TypeOf((*KubernetesCorrelationOutcome)(nil)).Elem()},
		{name: "KubernetesCorrelationDecision", want: reflect.TypeOf((*KubernetesCorrelationDecision)(nil)).Elem()},
		{name: "KubernetesCorrelationWrite", want: reflect.TypeOf((*KubernetesCorrelationWrite)(nil)).Elem()},
		{name: "KubernetesCorrelationWriteResult", want: reflect.TypeOf((*KubernetesCorrelationWriteResult)(nil)).Elem()},
		{name: "KubernetesCorrelationWriter", want: reflect.TypeOf((*KubernetesCorrelationWriter)(nil)).Elem()},
		{name: "KubernetesCorrelationHandler", want: reflect.TypeOf((*KubernetesCorrelationHandler)(nil)).Elem()},
		{name: "KubernetesCorrelationEdgeWriter", want: reflect.TypeOf((*KubernetesCorrelationEdgeWriter)(nil)).Elem()},
		{name: "KubernetesCorrelationMaterializationHandler", want: reflect.TypeOf((*KubernetesCorrelationMaterializationHandler)(nil)).Elem()},
		{name: "PostgresKubernetesCorrelationWriter", want: reflect.TypeOf((*PostgresKubernetesCorrelationWriter)(nil)).Elem()},
		{name: "SourceImageNode", want: reflect.TypeOf((*SourceImageNode)(nil)).Elem()},
		{name: "SourceImageDigestJoinIndex", want: reflect.TypeOf((*SourceImageDigestJoinIndex)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		KubernetesCorrelationExact,
		KubernetesCorrelationDerived,
		KubernetesCorrelationAmbiguous,
		KubernetesCorrelationUnresolved,
		KubernetesCorrelationStale,
		KubernetesCorrelationRejected,
		KubernetesCorrelationNodesNotReadyFailureClass,
		KubernetesLiveHandleBinding,
		OCIRegistryBuildSourceImageDigestJoinIndexBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
