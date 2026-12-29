// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamescalation

import (
	"reflect"
	"testing"
)

var (
	_ = ExtractIAMEscalationEdges
	_ = MaterializationDomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "IAMEscalationResult", want: reflect.TypeOf((*IAMEscalationResult)(nil)).Elem()},
		{name: "IAMEscalationEdgeWriter", want: reflect.TypeOf((*IAMEscalationEdgeWriter)(nil)).Elem()},
		{name: "IAMEscalationMaterializationHandler", want: reflect.TypeOf((*IAMEscalationMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		IAMEscalationNodesNotReadyFailureClass,
		AWSHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
