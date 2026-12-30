// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"reflect"
	"testing"
)

var (
	_ = RetireTableDispositionFor
	_ = StandaloneScopeTableDispositions
	_ = StandaloneExplicitDeleteTables
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RetireTableEntry", want: reflect.TypeOf((*RetireTableEntry)(nil)).Elem()},
		{name: "StandaloneDisposition", want: reflect.TypeOf((*StandaloneDisposition)(nil)).Elem()},
		{name: "StandaloneTableEntry", want: reflect.TypeOf((*StandaloneTableEntry)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		StandaloneDispositionCascade,
		StandaloneDispositionSidecarBeforeScope,
		StandaloneDispositionExplicitBeforeScope,
		StandaloneDispositionExplicitAfterScope,
		StandaloneDispositionReaped,
		StandaloneDispositionKept,
		StandaloneDispositionNotAKey,
		StandaloneDispositionRepoOnly,
		StandaloneDispositionUnknown,
		RetireTableDispositions,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestRetireTableDispositionLookup(t *testing.T) {
	if len(RetireTableDispositions) == 0 {
		t.Fatal("RetireTableDispositions must not be empty")
	}
	for table := range RetireTableDispositions {
		if _, ok := RetireTableDispositionFor(table); !ok {
			t.Fatalf("RetireTableDispositionFor(%q) not found for a censused table", table)
		}
		break
	}
	if _, ok := RetireTableDispositionFor("__no_such_table__"); ok {
		t.Fatal("unclassified table must not return a disposition")
	}
	if entry, ok := RetireTableDispositionFor("security_alert_reconciliations_current"); !ok || entry.Disposition == "" {
		t.Fatalf("RetireTableDispositionFor(security_alert_reconciliations_current) = (%+v, %v), want classified entry", entry, ok)
	}
	if len(StandaloneScopeTableDispositions()) == 0 {
		t.Fatal("StandaloneScopeTableDispositions must not be empty")
	}
}
