// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance

import (
	"reflect"
	"testing"
)

var (
	_ = NodeMaterializationDomainDefinition
	_ = ExtractEC2InstanceNodeRows
	_ = ExtractEC2InstanceNodeRowsWithSkips
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "EC2InstanceNodeWriter", want: reflect.TypeOf((*EC2InstanceNodeWriter)(nil)).Elem()},
		{name: "EC2InstanceNodeMaterializationHandler", want: reflect.TypeOf((*EC2InstanceNodeMaterializationHandler)(nil)).Elem()},
		{name: "EC2InstanceNodeRetracter", want: reflect.TypeOf((*EC2InstanceNodeRetracter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EC2InstancePostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
