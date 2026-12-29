// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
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

// TestDecodeTypedFilePayloadFallbackPreservesExactInt64 proves the tolerant
// fallback phase renders a numeric repo_id above 2^53 exactly. The fast
// struct phase rejects a JSON number for the string field, so this shape
// always exercises the fallback map decode; through a plain json.Unmarshal
// the value becomes float64 and PayloadStr renders the scientific form.
func TestDecodeTypedFilePayloadFallbackPreservesExactInt64(t *testing.T) {
	t.Parallel()

	decoded, err := payloadstore.DecodeTypedFilePayload([]byte(`{"repo_id":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeTypedFilePayload() error = %v", err)
	}
	if decoded.RepoID != "9007199254740993" {
		t.Fatalf("RepoID = %q, want %q", decoded.RepoID, "9007199254740993")
	}
}

// TestParseFirstSeenPayloadHelpersWithExactInt64Ballast proves the two
// provenance readers still extract their string fields when the payload
// carries >2^53 integers at the top level and inside provenance. Both
// readers consume only strings, so the pin is that these persisted-fact
// decodes go through the exact decoder without losing the provenance map.
func TestParseFirstSeenPayloadHelpersWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	payload := `{"exact_metric":9007199254740993,"provenance":{` +
		`"selected_publish_source":"cassette",` +
		`"first_seen_at":"2026-12-22T00:00:00Z",` +
		`"exact_metric":9007199254740993}}`
	if got := ParseFirstSeenPayloadSource(payload); got != "cassette" {
		t.Fatalf("parseFirstSeenPayloadSource() = %q, want cassette", got)
	}
	offer, ok := ParseFirstSeenPayloadOffer(payload)
	if !ok {
		t.Fatal("parseFirstSeenPayloadOffer() ok = false, want parsed offer")
	}
	want := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if !offer.Equal(want) {
		t.Fatalf("parseFirstSeenPayloadOffer() = %v, want %v", offer, want)
	}
}
