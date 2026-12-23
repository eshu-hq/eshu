// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// scanOnePayloadRow feeds one raw payload column through scanJSONPayload.
func scanOnePayloadRow(t *testing.T, raw []byte) (map[string]any, error) {
	t.Helper()
	rows := &fake.Rows{Data: [][]any{{raw}}}
	if !rows.Next() {
		t.Fatal("fake rows did not advance")
	}
	var dbRows db.Rows = rows
	return scanJSONPayload(dbRows)
}

// TestScanJSONPayloadPreservesExactInt64AndNonNilEmpty proves the
// documentation payload decode keeps >2^53 integers exact, and that an
// empty object still returns a non-nil map: downstream evidence-packet
// shaping writes into the returned map, while the exact decoder returns
// nil for "{}".
func TestScanJSONPayloadPreservesExactInt64AndNonNilEmpty(t *testing.T) {
	t.Parallel()

	payload, err := scanOnePayloadRow(t, []byte(`{"exact_metric":9007199254740993}`))
	if err != nil {
		t.Fatalf("scanJSONPayload() error = %v", err)
	}
	if got, ok := payload["exact_metric"].(int64); !ok || got != 9007199254740993 {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(9007199254740993)", payload["exact_metric"], payload["exact_metric"])
	}

	empty, err := scanOnePayloadRow(t, []byte(`{}`))
	if err != nil {
		t.Fatalf("scanJSONPayload({}) error = %v", err)
	}
	if empty == nil {
		t.Fatal("scanJSONPayload({}) = nil map, want non-nil empty map")
	}
	empty["written"] = true // must not panic: callers mutate the map.
}

// TestDecodeSBOMAttachmentPreservesExactInt64 proves canonical_writes above
// 2^53 stays exact through IntVal instead of rounding through float64.
func TestDecodeSBOMAttachmentPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantWrites = 9007199254740993
	row, err := decodeSBOMAttestationAttachmentRow("fact-1", "reported", []byte(`{"canonical_writes":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeSBOMAttestationAttachmentRow() error = %v", err)
	}
	if row.CanonicalWrites != wantWrites {
		t.Fatalf("CanonicalWrites = %d, want %d", row.CanonicalWrites, wantWrites)
	}
}

// TestDecodeContainerImageIdentityPreservesExactInt64 proves a numeric
// digest above 2^53 renders exactly through StringVal instead of the
// float64 scientific form a plain json.Unmarshal produces.
func TestDecodeContainerImageIdentityPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeContainerImageIdentityRow("fact-1", "reported", []byte(`{"digest":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeContainerImageIdentityRow() error = %v", err)
	}
	if row.Digest != "9007199254740993" {
		t.Fatalf("Digest = %q, want %q", row.Digest, "9007199254740993")
	}
}
