// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestMain registers this package's capabilities before any test runs because
// package tests do not link root query registrations.
func TestMain(m *testing.M) {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: CapabilityDashboards, Support: Support()},
		querycontract.CapabilityRegistration{Capability: CapabilityRules, Support: Support()},
		querycontract.CapabilityRegistration{Capability: CapabilitySignals, Support: Support()},
	)
	os.Exit(m.Run())
}
