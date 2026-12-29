// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"testing"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
)

func TestGraphOwnerUsesLayer0CloudInventoryContract(t *testing.T) {
	t.Parallel()

	if len(cloudinventory.AllowlistedCloudResourceAttributeKeys()) == 0 {
		t.Fatal("expected non-empty allowlisted cloud resource attribute keys")
	}
}
