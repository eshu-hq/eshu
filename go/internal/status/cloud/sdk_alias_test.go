// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"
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

	// Pin historic zero/sample rendering from base commit 93fdea6fba alongside
	// SDK alias-identity checks.
	got := AWSFreshnessJSONFrom(AWSFreshnessSnapshot{})
	want := sdkcloud.AWSFreshnessJSONFrom(sdkcloud.AWSFreshnessSnapshot{})
	if got != nil || want != nil {
		t.Fatalf("AWSFreshnessJSONFrom(zero) = (%v, sdk=%v), want nil", got, want)
	}
	if len(RenderAWSScanLines(nil)) != 0 || len(sdkcloud.RenderAWSScanLines(nil)) != 0 {
		t.Fatal("RenderAWSScanLines(nil) != empty")
	}
	sample := []AWSScanStatus{{
		CollectorInstanceID: "aws-1",
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         "ec2",
		Status:              "succeeded",
		CommitStatus:        "committed",
	}}
	lines := RenderAWSScanLines(sample)
	wantLines := []string{
		"AWS cloud scans:",
		"  aws-1 123456789012/us-east-1/ec2 status=succeeded commit=committed api_calls=0 throttles=0 warnings=0 resources=0 relationships=0 tags=0",
	}
	if !slices.Equal(lines, wantLines) || !slices.Equal(lines, sdkcloud.RenderAWSScanLines(sample)) {
		t.Fatalf("RenderAWSScanLines(sample) = %q, want %q", lines, wantLines)
	}
}
