// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payload_test

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestSourceOrderKeyOrdersByObservedAtThenFactID(t *testing.T) {
	t.Parallel()
	older := payload.SourceOrderKey(facts.Envelope{
		ObservedAt: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		FactID:     "fact-z",
	})
	newer := payload.SourceOrderKey(facts.Envelope{
		ObservedAt: time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC),
		FactID:     "fact-a",
	})
	if newer <= older {
		t.Fatalf("payloadcore.SourceOrderKey() newer=%q should sort greater than older=%q regardless of fact id", newer, older)
	}
}

func TestSourceOrderKeyTiesBreakOnFactID(t *testing.T) {
	t.Parallel()
	sameInstant := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	low := payload.SourceOrderKey(facts.Envelope{ObservedAt: sameInstant, FactID: "fact-aaa"})
	high := payload.SourceOrderKey(facts.Envelope{ObservedAt: sameInstant, FactID: "fact-bbb"})
	if high <= low {
		t.Fatalf("payloadcore.SourceOrderKey() equal timestamps should tie-break on FactID: high=%q, low=%q", high, low)
	}
}

func TestSourceOrderKeyFixedWidthTimestampNeverMisordersAcrossFractionalDigitCounts(t *testing.T) {
	t.Parallel()
	whole := payload.SourceOrderKey(facts.Envelope{
		ObservedAt: time.Date(2026, time.January, 1, 0, 0, 5, 0, time.UTC),
		FactID:     "f",
	})
	fractional := payload.SourceOrderKey(facts.Envelope{
		ObservedAt: time.Date(2026, time.January, 1, 0, 0, 5, 500000000, time.UTC),
		FactID:     "f",
	})
	if fractional <= whole {
		t.Fatalf("payloadcore.SourceOrderKey() fractional=%q should sort greater than whole=%q", fractional, whole)
	}
	if len(whole) != len(fractional) {
		t.Fatalf("payloadcore.SourceOrderKey() timestamps must be fixed-width: whole=%q (%d) fractional=%q (%d)", whole, len(whole), fractional, len(fractional))
	}
}

func TestSourceOrderKeyNormalizesNonUTCToUTC(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("test-offset", -5*60*60)
	local := time.Date(2026, time.January, 1, 12, 0, 0, 0, loc)
	gotLocal := payload.SourceOrderKey(facts.Envelope{ObservedAt: local, FactID: "fact"})
	gotUTC := payload.SourceOrderKey(facts.Envelope{ObservedAt: local.UTC(), FactID: "fact"})
	if gotLocal != gotUTC {
		t.Fatalf("payloadcore.SourceOrderKey() must normalize to UTC: local=%q utc=%q", gotLocal, gotUTC)
	}
}

func TestPreferMaxSourceOrderKeyPrefersNilExisting(t *testing.T) {
	t.Parallel()
	if !payload.PreferMaxSourceOrderKey(nil, map[string]any{payload.SourceOrderKeyField: "any"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = false, want true when existing is nil")
	}
}

func TestPreferMaxSourceOrderKeyPrefersGreaterKey(t *testing.T) {
	t.Parallel()
	existing := map[string]any{payload.SourceOrderKeyField: "1000-low"}
	if !payload.PreferMaxSourceOrderKey(existing, map[string]any{payload.SourceOrderKeyField: "2000-high"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = false, want true when candidate key is greater")
	}
	if payload.PreferMaxSourceOrderKey(existing, map[string]any{payload.SourceOrderKeyField: "0500-lower"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = true, want false when candidate key is lower")
	}
}

func TestPreferMaxSourceOrderKeyRejectsEqualKey(t *testing.T) {
	t.Parallel()
	existing := map[string]any{payload.SourceOrderKeyField: "1000-same"}
	if payload.PreferMaxSourceOrderKey(existing, map[string]any{payload.SourceOrderKeyField: "1000-same"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = true, want false for an equal key (existing stays stable)")
	}
}

func TestPreferMaxSourceOrderKeyFailsSafeOnMissingField(t *testing.T) {
	t.Parallel()
	if !payload.PreferMaxSourceOrderKey(map[string]any{payload.SourceOrderKeyField: "1000"}, map[string]any{"other": "value"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = false, want true (fail-safe replace) when candidate is missing the order key")
	}
	if !payload.PreferMaxSourceOrderKey(map[string]any{"other": "value"}, map[string]any{payload.SourceOrderKeyField: "1000"}) {
		t.Fatal("payloadcore.PreferMaxSourceOrderKey() = false, want true (fail-safe replace) when existing is missing the order key")
	}
}
