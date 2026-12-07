// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestMain(m *testing.M) {
	maxProduction := querycontract.TruthLevelDerived
	maxFull := querycontract.TruthLevelDerived
	maxAuth := querycontract.TruthLevelDerived
	maxLite := querycontract.TruthLevelDerived
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: "code_search.content_search",
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   &maxLite,
				LocalAuthoritativeMax: &maxAuth,
				LocalFullStackMax:     &maxFull,
				ProductionMax:         &maxProduction,
				RequiredProfile:       querycontract.ProfileLocalLightweight,
			},
		},
	)
	os.Exit(m.Run())
}
