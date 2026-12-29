// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "SourceLayer", want: reflect.TypeOf((*SourceLayer)(nil)).Elem()},
		{name: "CloudInventoryRecord", want: reflect.TypeOf((*CloudInventoryRecord)(nil)).Elem()},
		{name: "CloudInventoryEvidenceLoader", want: reflect.TypeOf((*CloudInventoryEvidenceLoader)(nil)).Elem()},
		{name: "CloudIdentityPolicyEvidenceRecord", want: reflect.TypeOf((*CloudIdentityPolicyEvidenceRecord)(nil)).Elem()},
		{name: "CloudIdentityPolicyEvidenceLoader", want: reflect.TypeOf((*CloudIdentityPolicyEvidenceLoader)(nil)).Elem()},
		{name: "CloudResourceChangeEvidenceRecord", want: reflect.TypeOf((*CloudResourceChangeEvidenceRecord)(nil)).Elem()},
		{name: "CloudResourceChangeEvidenceLoader", want: reflect.TypeOf((*CloudResourceChangeEvidenceLoader)(nil)).Elem()},
		{name: "CloudTagEvidenceRecord", want: reflect.TypeOf((*CloudTagEvidenceRecord)(nil)).Elem()},
		{name: "CloudTagEvidenceLoader", want: reflect.TypeOf((*CloudTagEvidenceLoader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		SourceLayerDeclared,
		SourceLayerApplied,
		SourceLayerObserved,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
