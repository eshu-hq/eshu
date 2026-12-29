// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "QuarantinedFactRecord", want: reflect.TypeOf((*QuarantinedFactRecord)(nil)).Elem()},
		{name: "QuarantinedFactWriter", want: reflect.TypeOf((*QuarantinedFactWriter)(nil)).Elem()},
		{name: "QuarantinedFact", want: reflect.TypeOf((*QuarantinedFact)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
