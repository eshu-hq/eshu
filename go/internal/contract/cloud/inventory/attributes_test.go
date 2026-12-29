// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import "testing"

func TestAllowlistedCloudResourceAttributeKeysNonEmpty(t *testing.T) {
	t.Parallel()

	if len(allowlistedCloudResourceAttributeKeys) == 0 {
		t.Fatal("expected non-empty allowlisted cloud resource attribute keys")
	}
	if !IsAllowlistedCloudResourceAttributeKey("runtime") {
		t.Fatal("expected runtime to be allowlisted")
	}
	if len(AllowlistedCloudResourceResourceTypes()) == 0 {
		t.Fatal("expected non-empty allowlisted cloud resource types")
	}
}
