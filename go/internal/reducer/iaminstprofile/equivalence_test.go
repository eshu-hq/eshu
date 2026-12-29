// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iaminstprofile

import (
	"reflect"
	"testing"
)

var (
	_ = ExtractIAMInstanceProfileRoleEdgeRows
	_ = MaterializationDomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "IAMInstanceProfileRoleEdgeWriter", want: reflect.TypeOf((*IAMInstanceProfileRoleEdgeWriter)(nil)).Elem()},
		{name: "IAMInstanceProfileRoleMaterializationHandler", want: reflect.TypeOf((*IAMInstanceProfileRoleMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		IAMInstanceProfileRoleEvidenceSource,
		IAMInstanceProfileRoleNodesNotReadyFailureClass,
		AWSHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
