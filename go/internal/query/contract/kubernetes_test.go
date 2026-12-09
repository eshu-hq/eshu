// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestKubernetesLiveCapabilitiesRegistered(t *testing.T) {
	t.Parallel()

	matrix := querycontract.CompatibilityCapabilityMatrix()
	for _, capability := range []string{
		kubernetes.ResourcesCapability,
		kubernetes.ResourceSummaryCapability,
		kubernetes.TopologyCapability,
	} {
		sup, ok := querycontract.CapabilitySupportFor(capability)
		if !ok {
			t.Fatalf("CapabilitySupportFor(%q) ok = false, want true", capability)
		}
		if sup.RequiredProfile != kubernetes.Support().RequiredProfile {
			t.Fatalf("CapabilitySupportFor(%q).RequiredProfile = %q, want %q",
				capability, sup.RequiredProfile, kubernetes.Support().RequiredProfile)
		}
		if !slices.Contains(canonicalCapabilityOrder, capability) {
			t.Fatalf("canonicalCapabilityOrder missing %q", capability)
		}
		if _, exists := matrix[capability]; !exists {
			t.Fatalf("CompatibilityCapabilityMatrix missing %q", capability)
		}
	}
}
