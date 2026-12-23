// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import "testing"

// TestDecodeServiceCatalogCorrelationRowPreservesExactInt64 proves a numeric
// entity_ref above 2^53 renders exactly through StringVal instead of the
// float64 scientific form a plain json.Unmarshal produces.
func TestDecodeServiceCatalogCorrelationRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeServiceCatalogCorrelationRow("fact-1", []byte(`{"provider":"backstage","entity_ref":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeServiceCatalogCorrelationRow() error = %v", err)
	}
	if row.EntityRef != "9007199254740993" {
		t.Fatalf("EntityRef = %q, want %q", row.EntityRef, "9007199254740993")
	}
}
