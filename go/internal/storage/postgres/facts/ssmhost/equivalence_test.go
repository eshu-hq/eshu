// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"reflect"
	"testing"
)

var (
	_ = PartitionEnvelopes
	_ = HostTuplesFromEnvelopes
	_ = BuildInventoryIndex
	_ = NewLoader
	_ = BuildActiveHostFactsSQL
	_ = BuildActiveApplicationFactsSQL
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "HostInventory", want: reflect.TypeOf((*HostInventory)(nil)).Elem()},
		{name: "InventoryIndex", want: reflect.TypeOf((*InventoryIndex)(nil)).Elem()},
		{name: "Loader", want: reflect.TypeOf((*Loader)(nil)).Elem()},
		{name: "Filter", want: reflect.TypeOf((*Filter)(nil)).Elem()},
		{name: "PackageFilter", want: reflect.TypeOf((*PackageFilter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		CandidateColumns,
		LastCaptureSQLHead,
		LastCaptureSQLTail,
		DefaultPageSize,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
