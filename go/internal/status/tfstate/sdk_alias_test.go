// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	sdktfstate "github.com/eshu-hq/eshu-sdk/runtimecontract/status/tfstate"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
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

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/tfstate",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/tfstate",
		Pins: map[string]sdklockstep.Pin{
			"MaxRecentWarnings":      {Local: MaxRecentWarnings, SDK: sdktfstate.MaxRecentWarnings, Want: 50},
			"MaxRecentWarningsTotal": {Local: MaxRecentWarningsTotal, SDK: sdktfstate.MaxRecentWarningsTotal, Want: 200},
		},
	})

	if ReportJSONFrom(Report{}) != sdktfstate.ReportJSONFrom(sdktfstate.Report{}) {
		t.Fatal("ReportJSONFrom(zero) diverged from pinned runtimecontract SDK")
	}
}
