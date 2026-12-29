// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import "testing"

func TestResultZeroValue(t *testing.T) {
	r := Result{ScopeID: "s1", GenerationID: "g1", RecordCount: 3, FingerprintsChanged: true}
	if r.ScopeID != "s1" || r.RecordCount != 3 || !r.FingerprintsChanged {
		t.Fatalf("unexpected Result: %+v", r)
	}
}
