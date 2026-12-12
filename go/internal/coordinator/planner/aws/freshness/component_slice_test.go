// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// sliceConfig renders one target_scopes entry per allowed_services list.
func sliceConfig(t *testing.T, serviceLists ...[]string) json.RawMessage {
	t.Helper()
	targets := make([]map[string]any, 0, len(serviceLists))
	for _, services := range serviceLists {
		targets = append(targets, map[string]any{
			"account_id":       "123456789012",
			"allowed_regions":  []string{"us-east-1"},
			"allowed_services": services,
		})
	}
	raw, err := json.Marshal(map[string]any{"target_scopes": targets})
	if err != nil {
		t.Fatalf("marshal component config: %v", err)
	}
	return raw
}

func TestCheckServiceSliceAccepts(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		slice  string
		config json.RawMessage
	}{
		{name: "multi-service slice", slice: "core", config: sliceConfig(t, []string{"guardduty", "inspector2"})},
		{name: "multi-service slice without a config block", slice: "core"},
		{name: "non-dedicated service slice with unreadable scopes", slice: "ecr", config: json.RawMessage(`{`)},
		{name: "own service", slice: "guardduty", config: sliceConfig(t, []string{"guardduty"}, []string{"GuardDuty"})},
		{name: "inspector alias of the slice", slice: "inspector2", config: sliceConfig(t, []string{"inspector"})},
		{name: "inspector slice with inspector2", slice: "inspector", config: sliceConfig(t, []string{"inspector2"})},
		{name: "organizations alias", slice: "org", config: sliceConfig(t, []string{"organizations"})},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := CheckServiceSlice(tt.slice, tt.config); err != nil {
				t.Fatalf("CheckServiceSlice(%q) error = %v, want nil", tt.slice, err)
			}
		})
	}
}

// TestCheckServiceSliceRejectsUnverifiableDedicatedSlice proves a dedicated
// slice whose services cannot be read does not pass the check.
func TestCheckServiceSliceRejectsUnverifiableDedicatedSlice(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		config json.RawMessage
	}{
		{name: "no config block"},
		{name: "null config block", config: json.RawMessage(`null`)},
		{name: "not JSON", config: json.RawMessage(`{`)},
		{name: "no target_scopes", config: json.RawMessage(`{}`)},
		{name: "empty target_scopes", config: json.RawMessage(`{"target_scopes":[]}`)},
		{name: "no allowed_services", config: json.RawMessage(`{"target_scopes":[{"account_id":"123456789012","allowed_regions":["us-east-1"]}]}`)},
		{name: "wildcard service", config: sliceConfig(t, []string{"*"})},
	} {
		for _, slice := range []string{"guardduty", "trustedadvisor"} {
			t.Run(slice+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				err := CheckServiceSlice(slice, tt.config)
				if !errors.Is(err, ErrInvalidComponentTargetScopes) {
					t.Fatalf("CheckServiceSlice(%q) error = %v, want ErrInvalidComponentTargetScopes", slice, err)
				}
				for _, want := range []string{slice, "target_scopes", "allowed_services"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error = %q, want it to name %q", err, want)
					}
				}
			})
		}
	}
}

func TestCheckServiceSliceReportsForeignServicesSortedAndUnique(t *testing.T) {
	t.Parallel()

	config := sliceConfig(t,
		[]string{"securityhub", "guardduty", "ec2"},
		[]string{"EC2", "securityhub", "guardduty"},
	)
	var sliceErr *ServiceSliceError
	if err := CheckServiceSlice("guardduty", config); !errors.As(err, &sliceErr) {
		t.Fatalf("CheckServiceSlice() error = %v, want *ServiceSliceError", err)
	}
	if want := []string{"ec2", "securityhub"}; sliceErr.Slice != "guardduty" || sliceErr.Service != "guardduty" || !slices.Equal(sliceErr.Foreign, want) {
		t.Fatalf("error = %+v, want slice and service guardduty, foreign %v", sliceErr, want)
	}
	want := `slice "guardduty" is dedicated to guardduty but target_scopes allowed_services also lists ec2, securityhub: ` +
		"limit allowed_services to guardduty, or rename the slice to a multi-service label such as core"
	if got := sliceErr.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
