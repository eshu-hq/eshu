// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenancestore

import (
	"reflect"
	"testing"
)

var (
	_ = NewRepositoryReindexStore
	_ = NewStatusRequestStore
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RepositoryReindexStore", want: reflect.TypeOf((*RepositoryReindexStore)(nil)).Elem()},
		{name: "StatusRequestStore", want: reflect.TypeOf((*StatusRequestStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
