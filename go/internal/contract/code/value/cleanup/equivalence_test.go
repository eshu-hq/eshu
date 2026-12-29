// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CurrentGeneration", want: reflect.TypeOf((*CurrentGeneration)(nil)).Elem()},
		{name: "CurrentGenerationReader", want: reflect.TypeOf((*CurrentGenerationReader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
