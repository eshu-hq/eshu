// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package join

import "testing"

func TestDefaultECSTfstateLookupCap(t *testing.T) {
	t.Parallel()

	if DefaultECSTfstateLookupCap != 5000 {
		t.Fatalf("DefaultECSTfstateLookupCap = %d, want 5000", DefaultECSTfstateLookupCap)
	}
}
