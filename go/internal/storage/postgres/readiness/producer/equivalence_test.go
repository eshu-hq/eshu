// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ImpactStore", want: reflect.TypeOf((*ImpactStore)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ImpactProducerStateQuery,
		RuntimeProducerStatesQuery,
		RunsOnIntentStatesQuery,
		RuntimeProducerAndRunsOnStatesQuery,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
