// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpfreshnessstore

import (
	"reflect"
	"testing"
)

var (
	_ = NewGCPFreshnessStore
	_ = GCPFreshnessSchemaSQL
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "GCPFreshnessStore", want: reflect.TypeOf((*GCPFreshnessStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
