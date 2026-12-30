// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targets

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CompositionTargetKey", want: reflect.TypeOf((*CompositionTargetKey)(nil)).Elem()},
		{name: "CompositionTargetStore", want: reflect.TypeOf((*CompositionTargetStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
