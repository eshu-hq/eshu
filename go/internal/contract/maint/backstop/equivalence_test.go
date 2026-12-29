// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Partition", want: reflect.TypeOf((*Partition)(nil)).Elem()},
		{name: "DriftCandidate", want: reflect.TypeOf((*DriftCandidate)(nil)).Elem()},
		{name: "CorpusState", want: reflect.TypeOf((*CorpusState)(nil)).Elem()},
		{name: "WindowSnapshot", want: reflect.TypeOf((*WindowSnapshot)(nil)).Elem()},
		{name: "RepairResult", want: reflect.TypeOf((*RepairResult)(nil)).Elem()},
		{name: "LeaseStore", want: reflect.TypeOf((*LeaseStore)(nil)).Elem()},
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
		DefaultShardCount,
		DefaultWindowLimit,
		DefaultPollInterval,
		DefaultWorkers,
		DefaultLeaseTTL,
		ErrLeaseLost,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
