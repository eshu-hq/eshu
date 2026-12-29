// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"reflect"
	"testing"
)

var (
	_ = CodeReachabilitySchemaSQL
	_ = NewCodeReachabilityStore
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CodeReachabilityStore", want: reflect.TypeOf((*CodeReachabilityStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		CompleteRunGateSQL,
		ReachabilityRunGateSQL,
		DeltaLoadOutcomeLoaded,
		DeltaLoadOutcomeBaseUnavailable,
		CodeReachabilityVerdictSchemaEpoch,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
