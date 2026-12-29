// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"slices"
	"testing"
)

func TestSecretsIAMTrustChainBuildFactKinds(t *testing.T) {
	t.Parallel()

	kinds := SecretsIAMTrustChainBuildFactKinds()
	if len(kinds) == 0 || !slices.Contains(kinds, AWSIAMPrincipalFactKind) {
		t.Fatalf("unexpected trust chain build fact kinds: %v", kinds)
	}
	kinds[0] = "mutated"
	if SecretsIAMTrustChainBuildFactKinds()[0] == "mutated" {
		t.Fatal("SecretsIAMTrustChainBuildFactKinds must return a clone")
	}
}
