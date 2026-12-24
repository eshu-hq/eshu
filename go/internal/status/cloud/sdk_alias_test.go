// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"testing"

	sdkcloud "github.com/eshu-hq/eshu-sdk/runtimecontract/status/cloud"
)

var (
	_ *AWSFreshnessJSON     = (*sdkcloud.AWSFreshnessJSON)(nil)
	_ *AWSFreshnessSnapshot = (*sdkcloud.AWSFreshnessSnapshot)(nil)
	_ *AWSScanJSON          = (*sdkcloud.AWSScanJSON)(nil)
	_ *AWSScanStatus        = (*sdkcloud.AWSScanStatus)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	got := AWSFreshnessJSONFrom(AWSFreshnessSnapshot{})
	want := sdkcloud.AWSFreshnessJSONFrom(sdkcloud.AWSFreshnessSnapshot{})
	if (got == nil) != (want == nil) {
		t.Fatalf("AWSFreshnessJSONFrom(zero) = %v, want %v", got, want)
	}
	if len(RenderAWSScanLines(nil)) != len(sdkcloud.RenderAWSScanLines(nil)) {
		t.Fatalf("RenderAWSScanLines(nil) diverged from pinned runtimecontract SDK")
	}
}
