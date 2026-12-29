// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2usesprofile

import (
	"reflect"
	"testing"
)

var (
	_ = ExtractEC2UsesProfileEdgeRows
	_ = MaterializationDomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "EC2UsesProfileEdgeWriter", want: reflect.TypeOf((*EC2UsesProfileEdgeWriter)(nil)).Elem()},
		{name: "EC2UsesProfileMaterializationHandler", want: reflect.TypeOf((*EC2UsesProfileMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EC2UsesProfileNodesNotReadyFailureClass,
		AWSHandleBinding,
		EC2InstancePostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
