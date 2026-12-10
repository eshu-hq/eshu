// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestObservabilityAndIncidentFleetCapabilitiesRegistered(t *testing.T) {
	t.Parallel()

	matrix := querycontract.CompatibilityCapabilityMatrix()
	cases := []struct {
		capability string
		want       querycontract.CapabilitySupport
	}{
		{obsassets.CapabilityDashboards, obsassets.Support()},
		{obsassets.CapabilityRules, obsassets.Support()},
		{obsassets.CapabilitySignals, obsassets.Support()},
		{incident.CapabilityListIncidents, incident.FleetCapabilitySupport()},
		{incident.CapabilityListPagerDutyServices, incident.FleetCapabilitySupport()},
		{incident.CapabilityListEscalationPolicies, incident.FleetCapabilitySupport()},
		{incident.CapabilityGetOnCallSchedule, incident.FleetCapabilitySupport()},
	}
	for _, tc := range cases {
		sup, ok := querycontract.CapabilitySupportFor(tc.capability)
		if !ok {
			t.Fatalf("CapabilitySupportFor(%q) ok = false, want true", tc.capability)
		}
		if sup.RequiredProfile != tc.want.RequiredProfile {
			t.Fatalf("CapabilitySupportFor(%q).RequiredProfile = %q, want %q",
				tc.capability, sup.RequiredProfile, tc.want.RequiredProfile)
		}
		if sup.LocalLightweightMax != nil {
			t.Fatalf("CapabilitySupportFor(%q).LocalLightweightMax = %v, want nil", tc.capability, *sup.LocalLightweightMax)
		}
		if !slices.Contains(canonicalCapabilityOrder, tc.capability) {
			t.Fatalf("canonicalCapabilityOrder missing %q", tc.capability)
		}
		if _, exists := matrix[tc.capability]; !exists {
			t.Fatalf("CompatibilityCapabilityMatrix missing %q", tc.capability)
		}
	}
}
