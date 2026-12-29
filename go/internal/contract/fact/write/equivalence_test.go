// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import (
	"reflect"
	"testing"
)

var _ = DedupeRowsByFactID[string]

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Execer", want: reflect.TypeOf((*Execer)(nil)).Elem()},
		{name: "VersionedRow", want: reflect.TypeOf((*VersionedRow)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		BatchSize,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestDedupeRowsByFactIDLastWriteWins(t *testing.T) {
	type row struct{ id, val string }
	rows := []row{{"a", "1"}, {"b", "2"}, {"a", "3"}}
	got := DedupeRowsByFactID(rows, func(r row) string { return r.id })
	if len(got) != 2 || got[0].val != "2" || got[1].val != "3" {
		t.Fatalf("DedupeRowsByFactID = %+v, want [{b 2} {a 3}] in last-occurrence order", got)
	}
	if BatchSize != 1000 {
		t.Fatalf("BatchSize = %d, want 1000", BatchSize)
	}
}
