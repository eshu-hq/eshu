// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestScanFactEnvelopePreservesExactInt64 proves the index fact scan keeps
// a >2^53 payload integer exact instead of the rounded float64 a plain
// json.Unmarshal produces.
func TestScanFactEnvelopePreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{
		"fact-1", "scope-1", "gen-1", "supply_chain.impact_finding", "stable-1",
		"1.0.0", "reducer", int64(1), "reported",
		"reducer", "source-key-1", "https://example.invalid/1", "rec-1",
		time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), false,
		[]byte(`{"exact_metric":9007199254740993}`),
	}}}
	if !rows.Next() {
		t.Fatal("fake rows did not advance")
	}
	env, err := scanFactEnvelope(rows)
	if err != nil {
		t.Fatalf("scanFactEnvelope() error = %v", err)
	}
	if got, ok := env.Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(%d)", env.Payload["exact_metric"], env.Payload["exact_metric"], wantMetric)
	}
}
