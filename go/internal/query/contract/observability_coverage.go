// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/observability/coverage"
)

func init() {
	register(observabilityCoverageCorrelationsCapability, coverage.Support())
	register(obsassets.CapabilityDashboards, obsassets.Support())
	register(obsassets.CapabilityRules, obsassets.Support())
	register(obsassets.CapabilitySignals, obsassets.Support())
}
