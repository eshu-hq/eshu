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

func TestKubernetesTopologyMaterializationLogicVersionBumpedForCrossClusterSyncs(t *testing.T) {
	t.Parallel()

	if KubernetesTopologyMaterializationLogicVersion != 2 {
		t.Fatalf("KubernetesTopologyMaterializationLogicVersion = %d, want 2", KubernetesTopologyMaterializationLogicVersion)
	}
}
