// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"testing"
)

// TestReadStoredRowsPreservesExactInt64 proves a numeric artifact_digest
// above 2^53 in a stored correlation payload renders exactly through
// PayloadStr instead of the float64 scientific form a plain json.Unmarshal
// produces, so stored-row targeting keys stay stable.
func TestReadStoredRowsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	fakeDB := &verdictDB{stored: map[string]storedFact{
		"fact-exact": {payload: []byte(`{"artifact_digest":9007199254740993,"image_ref":"img","repository_id":"repo-1"}`)},
	}}
	tx, err := fakeDB.Begin(context.Background())
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	stored, err := readStoredCICDRunCorrelationRows(
		context.Background(), tx, "stored-by-id", []string{"fact-exact"},
	)
	if err != nil {
		t.Fatalf("readStoredCICDRunCorrelationRows() error = %v", err)
	}
	row, ok := stored["fact-exact"]
	if !ok {
		t.Fatalf("stored rows = %v, want fact-exact present", stored)
	}
	if row.artifactDigest != "9007199254740993" {
		t.Fatalf("artifactDigest = %q, want %q", row.artifactDigest, "9007199254740993")
	}
}
