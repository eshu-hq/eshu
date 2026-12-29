// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import "testing"

func TestIsPromotableImageJoinModeMatchesEdgeResolutionModes(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		joinModeDigest:            true,
		joinModeOwnedPodCRIDigest: true,
		joinModeTag:               false,
		"":                        false,
		"unexpected":              false,
	}
	for joinMode, want := range cases {
		if got := IsPromotableImageJoinMode(joinMode); got != want {
			t.Fatalf("IsPromotableImageJoinMode(%q) = %v, want %v", joinMode, got, want)
		}
	}
	if KubernetesCorrelationFactKind != "reducer_kubernetes_correlation" {
		t.Fatalf("KubernetesCorrelationFactKind = %q, want the persisted reducer fact kind", KubernetesCorrelationFactKind)
	}
}
