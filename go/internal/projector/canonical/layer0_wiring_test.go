// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"testing"

	contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

func TestLayer0ProjectorCanonicalWiring(t *testing.T) {
	if TerraformStateOwnershipTransientFailure != contractcanonical.TerraformStateOwnershipTransientFailure {
		t.Fatalf("alias mismatch for TransientFailure")
	}
	if TerraformStateOwnershipResolved != contractcanonical.TerraformStateOwnershipResolved {
		t.Fatalf("alias mismatch for Resolved")
	}
	var o TerraformStateOwnershipOutcome
	if o != TerraformStateOwnershipTransientFailure {
		t.Fatalf("zero value must be TransientFailure")
	}
}
