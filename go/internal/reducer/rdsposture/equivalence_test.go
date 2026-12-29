// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rdsposture

import (
	"reflect"
	"testing"
)

var (
	_ = MaterializationDomainDefinition
	_ = ExtractRDSPostureRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RDSPostureNodeWriter", want: reflect.TypeOf((*RDSPostureNodeWriter)(nil)).Elem()},
		{name: "RDSPostureMaterializationHandler", want: reflect.TypeOf((*RDSPostureMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		RDSPostureNodesNotReadyFailureClass,
		AWSHandleBinding,
		RDSPostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
