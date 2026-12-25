// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package thirdparty

import (
	"testing"

	sdkthirdparty "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/telemetry/contract/thirdparty",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty",
		Pins: map[string]sdklockstep.Pin{
			"FieldClassURIFragment":                {Local: FieldClassURIFragment, SDK: sdkthirdparty.FieldClassURIFragment, Want: "uri_fragment"},
			"FieldClassURIQuery":                   {Local: FieldClassURIQuery, SDK: sdkthirdparty.FieldClassURIQuery, Want: "uri_query"},
			"FieldClassURIUserinfo":                {Local: FieldClassURIUserinfo, SDK: sdkthirdparty.FieldClassURIUserinfo, Want: "uri_userinfo"},
			"MetricDimensionFieldClass":            {Local: MetricDimensionFieldClass, SDK: sdkthirdparty.MetricDimensionFieldClass, Want: "field_class"},
			"SpanAttrJiraChangelogEventsEmitted":   {Local: SpanAttrJiraChangelogEventsEmitted, SDK: sdkthirdparty.SpanAttrJiraChangelogEventsEmitted, Want: "jira.changelog_events_emitted"},
			"SpanAttrJiraChangelogPages":           {Local: SpanAttrJiraChangelogPages, SDK: sdkthirdparty.SpanAttrJiraChangelogPages, Want: "jira.changelog_pages"},
			"SpanAttrJiraIssuesEmitted":            {Local: SpanAttrJiraIssuesEmitted, SDK: sdkthirdparty.SpanAttrJiraIssuesEmitted, Want: "jira.issues_emitted"},
			"SpanAttrJiraMetadataObjectsEmitted":   {Local: SpanAttrJiraMetadataObjectsEmitted, SDK: sdkthirdparty.SpanAttrJiraMetadataObjectsEmitted, Want: "jira.metadata_objects_emitted"},
			"SpanAttrJiraMetadataObjectsScanned":   {Local: SpanAttrJiraMetadataObjectsScanned, SDK: sdkthirdparty.SpanAttrJiraMetadataObjectsScanned, Want: "jira.metadata_objects_scanned"},
			"SpanAttrJiraMetadataPages":            {Local: SpanAttrJiraMetadataPages, SDK: sdkthirdparty.SpanAttrJiraMetadataPages, Want: "jira.metadata_pages"},
			"SpanAttrJiraMetadataRedactions":       {Local: SpanAttrJiraMetadataRedactions, SDK: sdkthirdparty.SpanAttrJiraMetadataRedactions, Want: "jira.metadata_redactions"},
			"SpanAttrJiraPartialFailures":          {Local: SpanAttrJiraPartialFailures, SDK: sdkthirdparty.SpanAttrJiraPartialFailures, Want: "jira.partial_failures"},
			"SpanAttrJiraPermissionHiddenMetadata": {Local: SpanAttrJiraPermissionHiddenMetadata, SDK: sdkthirdparty.SpanAttrJiraPermissionHiddenMetadata, Want: "jira.permission_hidden_metadata"},
			"SpanAttrJiraRateLimits":               {Local: SpanAttrJiraRateLimits, SDK: sdkthirdparty.SpanAttrJiraRateLimits, Want: "jira.rate_limits"},
			"SpanAttrJiraRemoteLinkPages":          {Local: SpanAttrJiraRemoteLinkPages, SDK: sdkthirdparty.SpanAttrJiraRemoteLinkPages, Want: "jira.remote_link_pages"},
			"SpanAttrJiraRemoteLinksEmitted":       {Local: SpanAttrJiraRemoteLinksEmitted, SDK: sdkthirdparty.SpanAttrJiraRemoteLinksEmitted, Want: "jira.remote_links_emitted"},
			"SpanAttrJiraRemoteLinksRejected":      {Local: SpanAttrJiraRemoteLinksRejected, SDK: sdkthirdparty.SpanAttrJiraRemoteLinksRejected, Want: "jira.remote_links_rejected"},
			"SpanAttrJiraRetryAfterSeconds":        {Local: SpanAttrJiraRetryAfterSeconds, SDK: sdkthirdparty.SpanAttrJiraRetryAfterSeconds, Want: "jira.retry_after_seconds"},
			"SpanAttrJiraSearchPages":              {Local: SpanAttrJiraSearchPages, SDK: sdkthirdparty.SpanAttrJiraSearchPages, Want: "jira.search_pages"},
			"SpanAttrJiraStaleMetadata":            {Local: SpanAttrJiraStaleMetadata, SDK: sdkthirdparty.SpanAttrJiraStaleMetadata, Want: "jira.stale_metadata"},
			"SpanAttrJiraStaleWindows":             {Local: SpanAttrJiraStaleWindows, SDK: sdkthirdparty.SpanAttrJiraStaleWindows, Want: "jira.stale_windows"},
			"SpanAttrJiraUnsupportedMetadata":      {Local: SpanAttrJiraUnsupportedMetadata, SDK: sdkthirdparty.SpanAttrJiraUnsupportedMetadata, Want: "jira.unsupported_metadata"},
			"SpanAttrJiraUnsupportedProviderLinks": {Local: SpanAttrJiraUnsupportedProviderLinks, SDK: sdkthirdparty.SpanAttrJiraUnsupportedProviderLinks, Want: "jira.unsupported_provider_links"},
			"SpanJiraFetch":                        {Local: SpanJiraFetch, SDK: sdkthirdparty.SpanJiraFetch, Want: "jira.fetch"},
			"SpanJiraObserve":                      {Local: SpanJiraObserve, SDK: sdkthirdparty.SpanJiraObserve, Want: "jira.observe"},
			"SpanPagerDutyFetch":                   {Local: SpanPagerDutyFetch, SDK: sdkthirdparty.SpanPagerDutyFetch, Want: "pagerduty.fetch"},
			"SpanPagerDutyObserve":                 {Local: SpanPagerDutyObserve, SDK: sdkthirdparty.SpanPagerDutyObserve, Want: "pagerduty.observe"},
		},
	})
}
