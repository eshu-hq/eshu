// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2blockkms

import (
	"reflect"
	"testing"
)

var (
	_ = MaterializationDomainDefinition
	_ = ExtractEC2BlockDeviceKMSPostureRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "EC2BlockDeviceKMSPostureNodeWriter", want: reflect.TypeOf((*EC2BlockDeviceKMSPostureNodeWriter)(nil)).Elem()},
		{name: "EC2BlockDeviceKMSPostureMaterializationHandler", want: reflect.TypeOf((*EC2BlockDeviceKMSPostureMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EC2BlockDeviceKMSPostureNodesNotReadyFailureClass,
		AWSHandleBinding,
		EC2InstancePostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
