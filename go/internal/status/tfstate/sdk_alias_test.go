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

	if MaxRecentWarnings != sdktfstate.MaxRecentWarnings ||
		MaxRecentWarningsTotal != sdktfstate.MaxRecentWarningsTotal {
		t.Fatal("tfstate constant alias diverged from pinned runtimecontract SDK")
	}
	if ReportJSONFrom(Report{}) != sdktfstate.ReportJSONFrom(sdktfstate.Report{}) {
		t.Fatal("ReportJSONFrom(zero) diverged from pinned runtimecontract SDK")
	}
}
