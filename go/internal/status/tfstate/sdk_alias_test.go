// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	sdktfstate "github.com/eshu-hq/eshu-sdk/runtimecontract/status/tfstate"
)

var (
	_ *LocatorSerial  = (*sdktfstate.LocatorSerial)(nil)
	_ *LocatorWarning = (*sdktfstate.LocatorWarning)(nil)
	_ *Report         = (*sdktfstate.Report)(nil)
	_ *ReportJSON     = (*sdktfstate.ReportJSON)(nil)
	_ *WarningSummary = (*sdktfstate.WarningSummary)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic bounds from base commit 93fdea6fba alongside SDK
	// alias-identity checks.
	limits := []struct {
		name string
		got  int
		sdk  int
		want int
	}{
		{"MaxRecentWarnings", MaxRecentWarnings, sdktfstate.MaxRecentWarnings, 50},
		{"MaxRecentWarningsTotal", MaxRecentWarningsTotal, sdktfstate.MaxRecentWarningsTotal, 200},
	}
	for _, tc := range limits {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %d (sdk=%d), want %d", tc.name, tc.got, tc.sdk, tc.want)
		}
	}
	if ReportJSONFrom(Report{}) != sdktfstate.ReportJSONFrom(sdktfstate.Report{}) {
		t.Fatal("ReportJSONFrom(zero) diverged from pinned runtimecontract SDK")
	}
}
