// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import "testing"

func TestAllowlistedCloudResourceAttributeKeysNonEmpty(t *testing.T) {
	t.Parallel()

	keys := AllowlistedCloudResourceAttributeKeys()
	if len(keys) == 0 {
		t.Fatal("expected non-empty allowlisted cloud resource attribute keys")
	}
	if len(AllowlistedCloudResourceResourceTypes()) == 0 {
		t.Fatal("expected non-empty allowlisted cloud resource types")
	}
}
