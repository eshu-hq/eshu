// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"strings"
	"testing"
)

// TestNormalizeConfigChangePrefersItemAccountOverEnvelope pins the Wave 2
// migration of normalizeConfigChangeEvent to textutil.FirstNonEmpty: the
// padded item account ID wins over the envelope account, and a blank item
// region falls back to the envelope region with whitespace trimmed.
func TestNormalizeConfigChangePrefersItemAccountOverEnvelope(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"id": "event-1",
		"source": "aws.config",
		"detail-type": "Config Configuration Item Change",
		"account": "999999999999",
		"region": "us-east-1",
		"time": "2026-01-02T03:04:05Z",
		"detail": {"configurationItem": {
			"awsAccountId": "  123456789012  ",
			"awsRegion": "",
			"resourceType": "AWS::EC2::VPC",
			"resourceId": "vpc-1"
		}}
	}`)

	trigger, err := NormalizeEventBridge(payload)
	if err != nil {
		t.Fatalf("NormalizeEventBridge returned error: %v", err)
	}
	if got := trigger.AccountID; got != "123456789012" {
		t.Fatalf("AccountID = %q, want the trimmed item account", got)
	}
	if got := trigger.Region; got != "us-east-1" {
		t.Fatalf("Region = %q, want the envelope region fallback", got)
	}
}

// TestServiceKindFromCloudTrailErrorNamesFirstNonEmptySource pins the error
// half of the same migration: the unsupported-source error quotes the first
// non-blank of (eventSource, source), trimmed, so operators see the value
// that was actually tried.
func TestServiceKindFromCloudTrailErrorNamesFirstNonEmptySource(t *testing.T) {
	t.Parallel()

	_, err := serviceKindFromCloudTrail("", "bogus.example.com")
	if err == nil {
		t.Fatal("serviceKindFromCloudTrail with unknown sources must fail")
	}
	if !strings.Contains(err.Error(), `"bogus.example.com"`) {
		t.Fatalf("error = %q, want it to quote the event source", err)
	}

	_, err = serviceKindFromCloudTrail("ignored.example", "  bogus.example.com  ")
	if err == nil {
		t.Fatal("serviceKindFromCloudTrail with unknown sources must fail")
	}
	if !strings.Contains(err.Error(), `"bogus.example.com"`) {
		t.Fatalf("error = %q, want the trimmed event source to take precedence", err)
	}
	if strings.Contains(err.Error(), "ignored.example") {
		t.Fatalf("error = %q, must not name the losing fallback source", err)
	}
}
