// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// TestServiceBridgeOutcomes13512 pins the #13512 Gap 2 root-cause verdict:
// service_ids = 0 across every workload-bearing finding on live ops-qa is
// catalog COVERAGE, not a reducer bug. ServiceIDs can only come from
// reducer_service_catalog_correlation rows (index.services, decoded in
// index_build.go), joined by exact RepositoryID in
// matchingSupplyChainServices -- the same exact-repository contract the
// workload join uses, and workloads populate on 114,391 live findings. The
// live fleet holds only 10 catalog rows across 2 scopes, so a finding whose
// repository no catalog row names truthfully stays service-less. These
// cases guard the three sides of that contract so a future change cannot
// silently break the positive path or start inventing services:
//
//   - positive: an exact catalog row for the finding's repository
//     populates ServiceIDs through the real finalize path;
//   - negative (the ops-qa shape): workload evidence with NO catalog rows
//     populates WorkloadIDs, leaves ServiceIDs empty, and names the gap in
//     missing evidence instead of fabricating a service;
//   - ambiguous: an ambiguous catalog row for the repository is rejected
//     with its specific missing-evidence reason and contributes no
//     ServiceID.
func TestServiceBridgeOutcomes13512(t *testing.T) {
	t.Parallel()

	const repository = "repository:r_bridge13512"
	base := func() scfinding.SupplyChainImpactFinding {
		return scfinding.SupplyChainImpactFinding{
			CVEID:           "CVE-2026-13512",
			PackageID:       "pkg:npm/bridge",
			ObservedVersion: "1.0.0",
			RepositoryID:    repository,
			Status:          scfinding.SupplyChainImpactAffectedExact,
		}
	}
	workload := supplychainmodel.WorkloadContext{
		FactID: "workload:bridge", RepositoryID: repository, WorkloadID: "workload-bridge",
	}

	t.Run("positive exact catalog row populates service", func(t *testing.T) {
		t.Parallel()
		finding := base()
		index := SupplyChainImpactIndex{
			workloads: []supplychainmodel.WorkloadContext{workload},
			services: []supplychainmodel.ServiceContext{{
				FactID: "catalog:exact", RepositoryID: repository,
				ServiceID: "service-bridge", WorkloadID: "workload-bridge", Outcome: "exact",
			}},
		}
		finalizeSupplyChainImpactFinding(&finding, index)
		if !slices.Equal(finding.ServiceIDs, []string{"service-bridge"}) {
			t.Fatalf("ServiceIDs = %v, want [service-bridge]", finding.ServiceIDs)
		}
		if !slices.Contains(finding.WorkloadIDs, "workload-bridge") {
			t.Fatalf("WorkloadIDs = %v, want workload-bridge present", finding.WorkloadIDs)
		}
	})

	t.Run("negative workload without catalog stays service-less", func(t *testing.T) {
		t.Parallel()
		finding := base()
		index := SupplyChainImpactIndex{
			workloads: []supplychainmodel.WorkloadContext{workload},
		}
		finalizeSupplyChainImpactFinding(&finding, index)
		if !slices.Equal(finding.WorkloadIDs, []string{"workload-bridge"}) {
			t.Fatalf("WorkloadIDs = %v, want [workload-bridge]", finding.WorkloadIDs)
		}
		if len(finding.ServiceIDs) != 0 {
			t.Fatalf("ServiceIDs = %v, want none: no catalog row exists, none may be invented", finding.ServiceIDs)
		}
		if !slices.Contains(finding.MissingEvidence, "service catalog correlation evidence missing") {
			t.Fatalf("MissingEvidence = %v, want it to name the service gap", finding.MissingEvidence)
		}
	})

	t.Run("ambiguous catalog row is rejected with reason", func(t *testing.T) {
		t.Parallel()
		finding := base()
		index := SupplyChainImpactIndex{
			workloads: []supplychainmodel.WorkloadContext{workload},
			services: []supplychainmodel.ServiceContext{{
				FactID: "catalog:ambiguous", RepositoryID: repository,
				ServiceID: "service-bridge", Outcome: "ambiguous",
			}},
		}
		finalizeSupplyChainImpactFinding(&finding, index)
		if len(finding.ServiceIDs) != 0 {
			t.Fatalf("ServiceIDs = %v, want none for an ambiguous catalog row", finding.ServiceIDs)
		}
		if !slices.Contains(finding.MissingEvidence, "service catalog evidence ambiguous") {
			t.Fatalf("MissingEvidence = %v, want the ambiguous reason", finding.MissingEvidence)
		}
		if slices.Contains(finding.MissingEvidence, "service evidence missing") ||
			slices.Contains(finding.MissingEvidence, "service catalog correlation evidence missing") {
			t.Fatalf("MissingEvidence = %v, generic reason must yield to the specific one", finding.MissingEvidence)
		}
	})
}
