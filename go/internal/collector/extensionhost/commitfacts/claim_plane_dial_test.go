// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// TestDialClaimPlaneSharesOneClient proves both binding faces hold the
// same client instance: one pool, timeout, and observer behind both
// faces, with no drift between them.
func TestDialClaimPlaneSharesOneClient(t *testing.T) {
	t.Parallel()

	binding := DialClaimPlane("http://claim-plane:8080", nil)
	if binding.ControlStore == nil || binding.Pinner == nil {
		t.Fatalf("DialClaimPlane returned nil face: %+v", binding)
	}
	control, ok := binding.ControlStore.(*claimplane.ClaimPlaneClient)
	if !ok {
		t.Fatalf("ControlStore has unexpected type %T", binding.ControlStore)
	}
	pinner, ok := binding.Pinner.(*claimplane.ClaimPlaneClient)
	if !ok {
		t.Fatalf("Pinner has unexpected type %T", binding.Pinner)
	}
	if control != pinner {
		t.Errorf("binding faces hold different clients: %p vs %p", control, pinner)
	}
}
