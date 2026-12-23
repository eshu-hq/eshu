// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alerts

import (
	"math"
	"testing"
)

// TestDecodeRowPreservesExactInt64 proves provider_alert_number and
// collection_pages_fetched above 2^53 reach the row exactly. Both the plain
// json.Unmarshal decode and the int64(FloatVal(...)) conversion round
// through float64, so 9007199254740993 became 9007199254740992.
func TestDecodeRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
		"provider":"github",
		"provider_alert_number":9007199254740993,
		"collection_pages_fetched":9223372036854775807
	}`)
	row, err := decodeRow("fact-1", "reported", raw)
	if err != nil {
		t.Fatalf("decodeRow() error = %v", err)
	}
	if got, want := row.ProviderAlert.ProviderAlertNumber, int64(9007199254740993); got != want {
		t.Fatalf("ProviderAlertNumber = %d, want %d", got, want)
	}
	if got := row.ProviderAlert.CollectionPagesFetched; got != math.MaxInt64 {
		t.Fatalf("CollectionPagesFetched = %d, want %d", got, int64(math.MaxInt64))
	}
}
