// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package thirdparty

import (
	"testing"

	sdkthirdparty "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic thirdparty telemetry literals from base commit 93fdea6fba
	// alongside SDK alias-identity checks.
	literals := []struct {
		name string
		got  string
		sdk  string
		want string
	}{
		{"FieldClassURIUserinfo", FieldClassURIUserinfo, sdkthirdparty.FieldClassURIUserinfo, "uri_userinfo"},
		{"FieldClassURIQuery", FieldClassURIQuery, sdkthirdparty.FieldClassURIQuery, "uri_query"},
		{"FieldClassURIFragment", FieldClassURIFragment, sdkthirdparty.FieldClassURIFragment, "uri_fragment"},
		{"MetricDimensionFieldClass", MetricDimensionFieldClass, sdkthirdparty.MetricDimensionFieldClass, "field_class"},
		{"SpanJiraFetch", SpanJiraFetch, sdkthirdparty.SpanJiraFetch, "jira.fetch"},
		{"SpanJiraObserve", SpanJiraObserve, sdkthirdparty.SpanJiraObserve, "jira.observe"},
		{"SpanPagerDutyFetch", SpanPagerDutyFetch, sdkthirdparty.SpanPagerDutyFetch, "pagerduty.fetch"},
		{"SpanPagerDutyObserve", SpanPagerDutyObserve, sdkthirdparty.SpanPagerDutyObserve, "pagerduty.observe"},
	}
	for _, tc := range literals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}
}
