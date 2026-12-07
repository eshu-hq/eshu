// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"testing"

	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestCloudDNSRecordsCapabilityRegistered(t *testing.T) {
	t.Parallel()

	sup, ok := querycontract.CapabilitySupportFor(queryclouddns.Capability)
	if !ok {
		t.Fatalf("CapabilitySupportFor(%q) ok = false, want true", queryclouddns.Capability)
	}
	if sup.LocalLightweightMax != nil {
		t.Fatalf("LocalLightweightMax = %v, want nil", *sup.LocalLightweightMax)
	}
	if sup.RequiredProfile != ProfileLocalAuthoritative {
		t.Fatalf("RequiredProfile = %q, want %q", sup.RequiredProfile, ProfileLocalAuthoritative)
	}
	for name, ceiling := range map[string]*querycontract.TruthLevel{
		"LocalAuthoritativeMax": sup.LocalAuthoritativeMax,
		"LocalFullStackMax":     sup.LocalFullStackMax,
		"ProductionMax":         sup.ProductionMax,
	} {
		if ceiling == nil || *ceiling != TruthLevelDerived {
			t.Fatalf("%s = %v, want %q", name, ceiling, TruthLevelDerived)
		}
	}
	if !slices.Contains(canonicalCapabilityOrder, queryclouddns.Capability) {
		t.Fatalf("canonicalCapabilityOrder missing %q", queryclouddns.Capability)
	}
	matrix := querycontract.CompatibilityCapabilityMatrix()
	if got, exists := matrix[queryclouddns.Capability]; !exists || got.RequiredProfile != ProfileLocalAuthoritative {
		t.Fatalf("CompatibilityCapabilityMatrix[%q] = (%+v, %v), want LocalAuthoritative", queryclouddns.Capability, got, exists)
	}
}
