// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import "testing"

func TestCrossScopeContracts(t *testing.T) {
	edges := CompletionEdges[string]()
	if len(edges) == 0 {
		t.Fatal("CompletionEdges must be non-empty")
	}
	if kind, ok := CollectorKindForProducerDomain("container_image_identity"); !ok || kind != "oci_registry" {
		t.Fatalf("CollectorKindForProducerDomain = (%q, %v)", kind, ok)
	}
	err := NewProducerNotReadyError("supply_chain_impact", "s1", "g1", []string{"ci_cd_run_correlation"})
	if !err.Retryable() || err.FailureClass() != ProducerNotReadyFailureClass {
		t.Fatalf("unexpected ProducerNotReadyError: %v", err)
	}
	w := ReadinessWait[string]{MissingKeys: []string{"a"}, MissingCount: 1, CommittedGenerationID: "g1"}
	if !w.KeysComplete() || !CommittedInGeneration(w, true, "g1") {
		t.Fatal("ReadinessWait helpers failed")
	}
}
