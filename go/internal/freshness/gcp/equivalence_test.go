// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"reflect"
	"testing"
)

var (
	_ = DeriveScopeID
	_ = AssetTypeFamily
	_ = LocationBucket
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ParentScopeKind", want: reflect.TypeOf((*ParentScopeKind)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		CollectorKind,
		ParentScopeOrganization,
		ParentScopeFolder,
		ParentScopeProject,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
