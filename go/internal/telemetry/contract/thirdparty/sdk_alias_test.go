// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package thirdparty

import (
	"testing"

	sdkthirdparty "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if FieldClassURIFragment != sdkthirdparty.FieldClassURIFragment ||
		MetricDimensionFieldClass != sdkthirdparty.MetricDimensionFieldClass ||
		SpanJiraFetch != sdkthirdparty.SpanJiraFetch ||
		SpanJiraObserve != sdkthirdparty.SpanJiraObserve ||
		SpanPagerDutyFetch != sdkthirdparty.SpanPagerDutyFetch ||
		SpanPagerDutyObserve != sdkthirdparty.SpanPagerDutyObserve {
		t.Fatal("thirdparty telemetry constant alias diverged from pinned runtimecontract SDK")
	}
}
