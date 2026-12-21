// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	securityalertv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityalert/v1"
)

func TestDecodeSecurityAlertScanningCoverage_RoundTrip(t *testing.T) {
	t.Parallel()

	want := securityalertv1.ScanningCoverage{
		AlertKind:                   securityalertv1.ScanningAlertKindSecretScanning,
		Provider:                    "github_secret_scanning",
		CollectionCoverageState:     securityalertv1.ScanningCoverageStateComplete,
		CollectionTruncated:         false,
		CollectionPagesFetched:      new(int64(1)),
		CollectionStateFilter:       new("all"),
		CollectionIncompleteReasons: []string{},
		SourceFreshness:             new("active"),
		AlertCount:                  new(int64(0)),
		CollectorInstanceID:         new("collector-security-alerts-1"),
	}
	payload, err := EncodeSecurityAlertScanningCoverage(want)
	if err != nil {
		t.Fatalf("EncodeSecurityAlertScanningCoverage() error = %v", err)
	}
	got, err := DecodeSecurityAlertScanningCoverage(Envelope{
		FactKind:      FactKindSecurityAlertScanningCoverage,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	})
	if err != nil {
		t.Fatalf("DecodeSecurityAlertScanningCoverage() error = %v", err)
	}
	// Empty slice with omitempty omits on marshal; normalize nil/empty slice compare.
	want.CollectionIncompleteReasons = nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roundtrip = %#v, want %#v", got, want)
	}
}

func TestDecodeSecurityAlertScanningCoverage_IncompleteWithReasons(t *testing.T) {
	t.Parallel()

	got, err := DecodeSecurityAlertScanningCoverage(Envelope{
		FactKind:      FactKindSecurityAlertScanningCoverage,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"alert_kind":                    "code_scanning",
			"provider":                      "github_code_scanning",
			"collection_coverage_state":     "incomplete",
			"collection_truncated":          true,
			"collection_pages_fetched":      int64(5),
			"collection_state_filter":       "all",
			"collection_incomplete_reasons": []any{"code_scanning_unavailable", "provider_open_alert_page_limit_reached"},
			"source_freshness":              "partial",
			"alert_count":                   int64(12),
			"collector_instance_id":         "collector-security-alerts-1",
		},
	})
	if err != nil {
		t.Fatalf("DecodeSecurityAlertScanningCoverage() error = %v", err)
	}
	if !got.CollectionTruncated || got.AlertCount == nil || *got.AlertCount != 12 {
		t.Fatalf("got = %#v", got)
	}
	if !reflect.DeepEqual(got.CollectionIncompleteReasons, []string{"code_scanning_unavailable", "provider_open_alert_page_limit_reached"}) {
		t.Fatalf("reasons = %#v", got.CollectionIncompleteReasons)
	}
}

func TestDecodeSecurityAlertScanningCoverage_RejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	base := func() map[string]any {
		return map[string]any{
			"alert_kind":                "code_scanning",
			"provider":                  "github_code_scanning",
			"collection_coverage_state": "complete",
			"collection_truncated":      false,
		}
	}

	cases := []struct {
		name      string
		mutate    func(map[string]any)
		wantField string
		forbidVal string
	}{
		{
			name:      "undeclared key rejected closed-world without echoing value",
			mutate:    func(m map[string]any) { m["raw_error"] = "ghp_sensitive_value_12345" },
			wantField: "raw_error",
			forbidVal: "ghp_sensitive_value_12345",
		},
		{
			name:      "blank alert_kind",
			mutate:    func(m map[string]any) { m["alert_kind"] = "   " },
			wantField: "alert_kind",
		},
		{
			name:      "invalid alert_kind enum",
			mutate:    func(m map[string]any) { m["alert_kind"] = "dependabot" },
			wantField: "alert_kind",
			forbidVal: "dependabot",
		},
		{
			name:      "blank provider",
			mutate:    func(m map[string]any) { m["provider"] = " \t " },
			wantField: "provider",
		},
		{
			name:      "blank collection_coverage_state",
			mutate:    func(m map[string]any) { m["collection_coverage_state"] = "" },
			wantField: "collection_coverage_state",
		},
		{
			name:      "invalid collection_coverage_state enum",
			mutate:    func(m map[string]any) { m["collection_coverage_state"] = "partial" },
			wantField: "collection_coverage_state",
			forbidVal: "partial",
		},
		{
			name:      "negative alert_count",
			mutate:    func(m map[string]any) { m["alert_count"] = -1 },
			wantField: "alert_count",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			payload := base()
			tc.mutate(payload)
			_, err := DecodeSecurityAlertScanningCoverage(Envelope{
				FactKind:      FactKindSecurityAlertScanningCoverage,
				SchemaVersion: "1.0.0",
				Payload:       payload,
			})
			if err == nil {
				t.Fatalf("DecodeSecurityAlertScanningCoverage() error = nil, want *DecodeError")
			}
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("error = %T, want *DecodeError", err)
			}
			if decodeErr.Classification != ClassificationInputInvalid {
				t.Fatalf("classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
			}
			if !strings.Contains(err.Error(), `field "`+tc.wantField+`"`) {
				t.Fatalf("error = %v, want field %q named", err, tc.wantField)
			}
			if tc.forbidVal != "" && strings.Contains(err.Error(), tc.forbidVal) {
				t.Fatalf("error echoed rejected value %q: %v", tc.forbidVal, err)
			}
		})
	}
}
