// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestScanningCoverageWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"alert_kind":"code_scanning",
		"provider":"github_code_scanning",
		"collection_coverage_state":"complete",
		"collection_truncated":false,
		"collection_pages_fetched":2,
		"collection_state_filter":"all",
		"collection_incomplete_reasons":["reason_a"],
		"source_freshness":"active",
		"alert_count":0,
		"collector_instance_id":"collector-security-alerts-1"}`,
		ScanningCoverage{
			AlertKind:                   ScanningAlertKindCodeScanning,
			Provider:                    "github_code_scanning",
			CollectionCoverageState:     ScanningCoverageStateComplete,
			CollectionTruncated:         false,
			CollectionPagesFetched:      new(int64(2)),
			CollectionStateFilter:       new("all"),
			CollectionIncompleteReasons: []string{"reason_a"},
			SourceFreshness:             new("active"),
			AlertCount:                  new(int64(0)),
			CollectorInstanceID:         new("collector-security-alerts-1"),
		})
	assertEncodes(t, ScanningCoverage{}, `{"alert_kind":"","provider":"","collection_coverage_state":"","collection_truncated":false}`)
}

func TestKnownScanningCoverageEnums(t *testing.T) {
	t.Parallel()

	if !reflect.DeepEqual(KnownScanningAlertKinds, []string{"code_scanning", "secret_scanning"}) {
		t.Fatalf("KnownScanningAlertKinds = %v", KnownScanningAlertKinds)
	}
	if !reflect.DeepEqual(KnownScanningCoverageStates, []string{"complete", "incomplete"}) {
		t.Fatalf("KnownScanningCoverageStates = %v", KnownScanningCoverageStates)
	}
}

// TestScanningCoverageIsMetadataOnly locks the closed flat key set so no raw
// secret, snippet, free-text error, map, or nested object can slip into
// ScanningCoverage.
func TestScanningCoverageIsMetadataOnly(t *testing.T) {
	t.Parallel()

	reviewed := map[string]bool{
		"alert_kind":                    true,
		"provider":                      true,
		"collection_coverage_state":     true,
		"collection_truncated":          true,
		"collection_pages_fetched":      true,
		"collection_state_filter":       true,
		"collection_incomplete_reasons": true,
		"source_freshness":              true,
		"alert_count":                   true,
		"collector_instance_id":         true,
	}

	typ := reflect.TypeOf(ScanningCoverage{})
	var seen []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		jsonKey := strings.Split(field.Tag.Get("json"), ",")[0]
		if !reviewed[jsonKey] {
			t.Errorf("unreviewed field %s (json:%q) on ScanningCoverage", field.Name, jsonKey)
		}
		seen = append(seen, jsonKey)

		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.String, reflect.Bool, reflect.Int64:
		case reflect.Slice:
			if ft.Elem().Kind() != reflect.String {
				t.Errorf("field %s slice elem kind = %s, want string", field.Name, ft.Elem().Kind())
			}
		default:
			t.Errorf("field %s kind = %s, want flat scalar or []string", field.Name, ft.Kind())
		}
	}
	slices.Sort(seen)
	if len(seen) != len(reviewed) {
		t.Fatalf("ScanningCoverage field count = %d, want %d (seen=%v)", len(seen), len(reviewed), seen)
	}
}
