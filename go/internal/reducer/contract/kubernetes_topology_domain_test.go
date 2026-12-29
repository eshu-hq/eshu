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

	// 3 (#13488): ownership derivation; 2 was cross-cluster syncs (#13458).
	if KubernetesTopologyMaterializationLogicVersion != 3 {
		t.Fatalf("KubernetesTopologyMaterializationLogicVersion = %d, want 3", KubernetesTopologyMaterializationLogicVersion)
	}
}
