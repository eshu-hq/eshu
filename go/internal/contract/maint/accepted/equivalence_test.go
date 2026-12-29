// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package accepted

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RelationshipGenerationActiveLookup", want: reflect.TypeOf((*RelationshipGenerationActiveLookup)(nil)).Elem()},
		{name: "RelationshipGenerationsCompleteLookup", want: reflect.TypeOf((*RelationshipGenerationsCompleteLookup)(nil)).Elem()},
		{name: "RelationshipGenerationsIncompleteScopesLookup", want: reflect.TypeOf((*RelationshipGenerationsIncompleteScopesLookup)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
