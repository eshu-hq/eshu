// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"reflect"
	"testing"
)

var (
	_ = EntityKey
	_ = GroupIDFromEntityKey
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "WinnerRow", want: reflect.TypeOf((*WinnerRow)(nil)).Elem()},
		{name: "WinnersFullSweepState", want: reflect.TypeOf((*WinnersFullSweepState)(nil)).Elem()},
		{name: "WinnersReader", want: reflect.TypeOf((*WinnersReader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EntityKeyPrefix,
		WinnersWatermarkNotReadyFailureClass,
		WinnersWatermarkStaleFailureClass,
		PayloadKeyFirstUnderlyingDataAt,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestEntityKeyRoundTrip(t *testing.T) {
	key := EntityKey("group-1")
	if key != EntityKeyPrefix+"group-1" {
		t.Fatalf("EntityKey = %q, want %q", key, EntityKeyPrefix+"group-1")
	}
	id, ok := GroupIDFromEntityKey(key)
	if !ok || id != "group-1" {
		t.Fatalf("GroupIDFromEntityKey(%q) = %q, %v; want group-1, true", key, id, ok)
	}
	if _, ok := GroupIDFromEntityKey(EntityKeyPrefix); ok {
		t.Fatal("bare prefix must not name a group")
	}
	if _, ok := GroupIDFromEntityKey("other:group-1"); ok {
		t.Fatal("foreign prefix must not parse as an advisory group key")
	}
}
