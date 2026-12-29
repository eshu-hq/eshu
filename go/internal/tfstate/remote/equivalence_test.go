// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remote

import "testing"

func TestResolveEmptyIndex(t *testing.T) {
	res := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{}, nil)
	if len(res.Evidence) != 0 || res.Forward.Linked != 0 || res.Reverse.Linked != 0 {
		t.Fatalf("unexpected resolution for empty index: %+v", res)
	}
}
