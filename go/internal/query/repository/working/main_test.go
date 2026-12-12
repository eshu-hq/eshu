// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestMain(m *testing.M) {
	localAuthoritativeMax := querycontract.TruthLevelExact
	localFullStackMax := querycontract.TruthLevelExact
	productionMax := querycontract.TruthLevelExact
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: Capability,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &localAuthoritativeMax,
				LocalFullStackMax:     &localFullStackMax,
				ProductionMax:         &productionMax,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
	)
	os.Exit(m.Run())
}
