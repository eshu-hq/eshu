// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
)

// TestNewRouterWiresOwnershipTerraformStateFallback proves the local API
// router wires the #12977 Leg 1b Terraform-state ARN fallback ports on the
// ownership handler. The reflective sweep in
// TestNewRouterWiresEveryFieldOrDocumentsWhyNot covers the TerraformStateARNs
// interface but not the concrete TerraformStateBackends resolver, so this
// test pins both explicitly.
func TestNewRouterWiresOwnershipTerraformStateFallback(t *testing.T) {
	t.Parallel()

	router := newFullyWiredTestRouter(t)
	if router.Ownership == nil {
		t.Fatal("router.Ownership = nil, want wired handler")
	}
	if router.Ownership.TerraformStateARNs == nil {
		t.Fatal("router.Ownership.TerraformStateARNs = nil, want wired active-state ARN lookup")
	}
	if router.Ownership.TerraformStateBackends == nil {
		t.Fatal("router.Ownership.TerraformStateBackends = nil, want wired backend-ownership resolver")
	}
}
