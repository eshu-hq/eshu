// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdklockstep

import (
	"strings"
	"testing"
)

// TestVerifyWholeSDKLockstepReportsMissingPinsInSortedOrder pins the Wave 2
// migration of verifyWholeSDKLockstep from the hand-rolled sortedKeys helper
// to slices.Sorted(maps.Keys(...)): missing-pin errors must be reported in
// ascending constant-name order regardless of map iteration order.
func TestVerifyWholeSDKLockstepReportsMissingPinsInSortedOrder(t *testing.T) {
	t.Parallel()

	sdkConsts := map[string]constValue{
		"zebra": {raw: "1"},
		"mango": {raw: "2"},
		"apple": {raw: "3"},
	}

	errs := verifyWholeSDKLockstep("sdk/pkg", sdkConsts, map[string]Pin{})
	if len(errs) != 4 {
		t.Fatalf("verifyWholeSDKLockstep returned %d errors %q, want the count mismatch plus 3 missing pins", len(errs), errs)
	}
	var missing []string
	for _, err := range errs {
		if strings.Contains(err, "is missing from pin table") {
			missing = append(missing, err)
		}
	}
	if len(missing) != 3 {
		t.Fatalf("missing-pin errors = %q, want 3", missing)
	}
	for i, want := range []string{"sdk/pkg.apple = 3", "sdk/pkg.mango = 2", "sdk/pkg.zebra = 1"} {
		if !strings.Contains(missing[i], want) {
			t.Fatalf("missing[%d] = %q, want it to name %q (full: %q)", i, missing[i], want, missing)
		}
	}
}
