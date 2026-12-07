// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestMain(m *testing.M) {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: ProvidersCapability, Support: ProvidersSupport()},
		querycontract.CapabilityRegistration{Capability: ModulesCapability, Support: ModulesSupport()},
	)
	os.Exit(m.Run())
}
