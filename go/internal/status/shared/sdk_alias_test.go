// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"testing"

	sdkshared "github.com/eshu-hq/eshu-sdk/runtimecontract/status/shared"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *NamedCount     = (*sdkshared.NamedCount)(nil)
	_ *NamedCountJSON = (*sdkshared.NamedCountJSON)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/shared",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/shared",
		Pins:     map[string]sdklockstep.Pin{},
	})

	if got, want := FormatTotals(nil), sdkshared.FormatTotals(nil); got != want || got != "none" {
		t.Fatalf("FormatTotals(nil) = %q (sdk=%q), want %q", got, want, "none")
	}
	totals := map[string]int{"active": 2, "failed": 1}
	if got, want := FormatTotals(totals), sdkshared.FormatTotals(totals); got != want || got != "active=2 failed=1" {
		t.Fatalf("FormatTotals() = %q (sdk=%q), want %q", got, want, "active=2 failed=1")
	}
	got := CountMap([]NamedCount{{Name: "a", Count: 1}, {Name: "a", Count: 2}})
	want := sdkshared.CountMap([]sdkshared.NamedCount{{Name: "a", Count: 1}, {Name: "a", Count: 2}})
	if got["a"] != want["a"] || got["a"] != 3 {
		t.Fatalf("CountMap() = %v (sdk=%v), want a=3", got, want)
	}
}
