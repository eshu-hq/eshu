// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
)

// TestStampPrebuiltFindingPayloadsPreservesExactInt64 proves stamping a
// prebuilt payload re-marshals a >2^53 integer exactly instead of the
// float64 rounding a plain json.Unmarshal produces, and that stamping an
// empty-object payload does not panic on the provenance write (the exact
// decoder returns a nil map for "{}", which the stamper must coalesce).
func TestStampPrebuiltFindingPayloadsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	stamp := FirstSeenStamp{
		FirstSeenAt:   time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
		PublishSource: "cassette",
	}
	rows := []factwrite.VersionedRow{
		{FactID: "fact-exact", StableFactKey: "key-exact", Payload: `{"exact_metric":9007199254740993}`},
		{FactID: "fact-empty", StableFactKey: "key-empty", Payload: `{}`},
	}
	stamps := map[string]FirstSeenStamp{"key-exact": stamp, "key-empty": stamp}
	if err := StampPrebuiltFindingPayloads(rows, stamps); err != nil {
		t.Fatalf("StampPrebuiltFindingPayloads() error = %v", err)
	}
	if !strings.Contains(rows[0].Payload, "9007199254740993") {
		t.Fatalf("stamped payload = %s, want exact digits 9007199254740993", rows[0].Payload)
	}
	if !strings.Contains(rows[1].Payload, "first_seen_at") {
		t.Fatalf("stamped empty payload = %s, want first_seen_at stamp", rows[1].Payload)
	}
}
