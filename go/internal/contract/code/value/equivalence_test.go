// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package value

import (
	"reflect"
	"testing"
)

var _ = BuildProgram

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ProgramInput", want: reflect.TypeOf((*ProgramInput)(nil)).Elem()},
		{name: "CallEdge", want: reflect.TypeOf((*CallEdge)(nil)).Elem()},
		{name: "ProgramAssemblyStats", want: reflect.TypeOf((*ProgramAssemblyStats)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
