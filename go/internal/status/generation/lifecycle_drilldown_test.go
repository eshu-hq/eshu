// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestLifecycleRecordJSONCarriesAndOmitsAWSWarningFields(t *testing.T) {
	t.Parallel()

	withWarnings := LifecycleRecord{
		ScopeID:           "aws:123456789012:us-east-1:aws",
		GenerationID:      "gen-1",
		ScopeKind:         "cloud_account",
		SourceSystem:      "aws",
		CollectorKind:     "aws",
		IsActive:          true,
		TriggerKind:       "scheduled",
		Status:            "active",
		DeniedServices:    []string{"ec2", "iam"},
		SkippedServices:   []string{"eks"},
		WarningCount:      3,
		WarningsTruncated: true,
	}
	rawWith, err := json.Marshal(withWarnings)
	if err != nil {
		t.Fatalf("marshal withWarnings: %v", err)
	}
	var roundTrip LifecycleRecord
	if err := json.Unmarshal(rawWith, &roundTrip); err != nil {
		t.Fatalf("unmarshal withWarnings: %v", err)
	}
	if !slices.Equal(roundTrip.DeniedServices, []string{"ec2", "iam"}) ||
		!slices.Equal(roundTrip.SkippedServices, []string{"eks"}) ||
		roundTrip.WarningCount != 3 ||
		!roundTrip.WarningsTruncated {
		t.Fatalf("round-tripped warning fields = %+v", roundTrip)
	}

	clean := LifecycleRecord{
		ScopeID:       "aws:123456789012:us-east-1:aws",
		GenerationID:  "gen-2",
		ScopeKind:     "cloud_account",
		SourceSystem:  "aws",
		CollectorKind: "aws",
		IsActive:      true,
		TriggerKind:   "scheduled",
		Status:        "active",
	}
	rawClean, err := json.Marshal(clean)
	if err != nil {
		t.Fatalf("marshal clean: %v", err)
	}
	var decodedClean map[string]any
	if err := json.Unmarshal(rawClean, &decodedClean); err != nil {
		t.Fatalf("unmarshal clean: %v", err)
	}
	for _, key := range []string{"denied_services", "skipped_services", "warning_count", "warnings_truncated"} {
		if _, ok := decodedClean[key]; ok {
			t.Fatalf("expected %q omitted when empty, got: %s", key, rawClean)
		}
	}
}
