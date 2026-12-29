// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import (
	"reflect"
	"testing"

	contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

// TestSharedIntentAliasesLayer0 pins the Wave 1A inversion: the prefetch and
// partition vocabulary this package re-exports must resolve to the identical
// Layer 0 definitions in go/internal/contract/intent.
func TestSharedIntentAliasesLayer0(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		got  any
		want any
	}{
		{"PrefetchKind", PrefetchKind(""), contractintent.PrefetchKind("")},
		{"PrefetchKindStats", PrefetchKindStats{}, contractintent.PrefetchKindStats{}},
		{"PrefetchStats", PrefetchStats{}, contractintent.PrefetchStats{}},
	} {
		if reflect.TypeOf(tc.got) != reflect.TypeOf(tc.want) {
			t.Fatalf("%s must alias contract/intent.%s", tc.name, tc.name)
		}
	}
	if PrefetchKindAcceptance != contractintent.PrefetchKindAcceptance {
		t.Fatal("PrefetchKindAcceptance must alias the Layer 0 value")
	}
	if PrefetchKindReadiness != contractintent.PrefetchKindReadiness {
		t.Fatal("PrefetchKindReadiness must alias the Layer 0 value")
	}
	if reflect.ValueOf(RecordPrefetch).Pointer() != reflect.ValueOf(contractintent.RecordPrefetch).Pointer() {
		t.Fatal("RecordPrefetch must alias the Layer 0 func")
	}
	if reflect.ValueOf(ContextWithPrefetchStats).Pointer() != reflect.ValueOf(contractintent.ContextWithPrefetchStats).Pointer() {
		t.Fatal("ContextWithPrefetchStats must alias the Layer 0 func")
	}
	if reflect.ValueOf(PartitionHashForKey).Pointer() != reflect.ValueOf(contractintent.PartitionHashForKey).Pointer() {
		t.Fatal("PartitionHashForKey must alias the Layer 0 func")
	}
	if reflect.ValueOf(PartitionForKey).Pointer() != reflect.ValueOf(contractintent.PartitionForKey).Pointer() {
		t.Fatal("PartitionForKey must alias the Layer 0 func")
	}
	if reflect.ValueOf(RowsForPartition).Pointer() != reflect.ValueOf(contractintent.RowsForPartition).Pointer() {
		t.Fatal("RowsForPartition must alias the Layer 0 func")
	}
}
