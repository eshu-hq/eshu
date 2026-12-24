// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"testing"

	sdkshared "github.com/eshu-hq/eshu-sdk/runtimecontract/status/shared"
)

var (
	_ *NamedCount     = (*sdkshared.NamedCount)(nil)
	_ *NamedCountJSON = (*sdkshared.NamedCountJSON)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	totals := map[string]int{"active": 2, "failed": 1}
	if got, want := FormatTotals(totals), sdkshared.FormatTotals(totals); got != want {
		t.Fatalf("FormatTotals() = %q, want %q", got, want)
	}
	got := CountMap([]NamedCount{{Name: "a", Count: 1}})
	want := sdkshared.CountMap([]sdkshared.NamedCount{{Name: "a", Count: 1}})
	if got["a"] != want["a"] {
		t.Fatalf("CountMap() = %v, want %v", got, want)
	}
}
