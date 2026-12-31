// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

func TestDomainKubernetesTopologyMaterializationIsKnown(t *testing.T) {
	t.Parallel()

	domain, err := ParseDomain("kubernetes_topology_materialization")
	if err != nil {
		t.Fatalf("ParseDomain() error = %v", err)
	}
	if domain != DomainKubernetesTopologyMaterialization {
		t.Fatalf("ParseDomain() = %q, want %q", domain, DomainKubernetesTopologyMaterialization)
	}
}

func TestKubernetesTopologyMaterializationLogicVersionBumpedForOwnership(t *testing.T) {
	t.Parallel()

	// 6 (#13679): live-object ownership propagation + hardened spoke affinity +
	// spoke BINDS_LIVE_WORKLOAD environment fallback;
	// 5 (#13622): warning-gated partial-snapshot GitOps absent-node retraction;
	// 4 (#13586): split-hub affinity + ApplicationSet exclusion;
	// 3 (#13488): ownership derivation; 2 (#13458): cross-cluster syncs.
	if KubernetesTopologyMaterializationLogicVersion != 6 {
		t.Fatalf("KubernetesTopologyMaterializationLogicVersion = %d, want 6", KubernetesTopologyMaterializationLogicVersion)
	}
}
