// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestMain registers the fleet incident and PagerDuty capabilities before any
// incident package test runs so handler tests exercise the same profile gates
// production enforces without linking the query root.
func TestMain(m *testing.M) {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: CapabilityListIncidents, Support: FleetCapabilitySupport()},
		querycontract.CapabilityRegistration{Capability: CapabilityListPagerDutyServices, Support: FleetCapabilitySupport()},
		querycontract.CapabilityRegistration{Capability: CapabilityListEscalationPolicies, Support: FleetCapabilitySupport()},
		querycontract.CapabilityRegistration{Capability: CapabilityGetOnCallSchedule, Support: FleetCapabilitySupport()},
	)
	os.Exit(m.Run())
}
