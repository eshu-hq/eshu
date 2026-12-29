// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package request

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RepositoryReindexRequest", want: reflect.TypeOf((*RepositoryReindexRequest)(nil)).Elem()},
		{name: "RequestState", want: reflect.TypeOf((*RequestState)(nil)).Elem()},
		{name: "ScanRequest", want: reflect.TypeOf((*ScanRequest)(nil)).Elem()},
		{name: "ReindexRequest", want: reflect.TypeOf((*ReindexRequest)(nil)).Elem()},
		{name: "StatusRequestStore", want: reflect.TypeOf((*StatusRequestStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		RequestStateIdle,
		RequestStatePending,
		RequestStateRunning,
		RequestStateCompleted,
		RequestStateFailed,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
