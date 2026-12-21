// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

func TestIsScopeRetirement(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{"nil payload", nil, false},
		{"empty payload", map[string]any{}, false},
		{"false marker", map[string]any{PayloadKeyScopeRetirement: false}, false},
		{"string marker", map[string]any{PayloadKeyScopeRetirement: "true"}, false},
		{"true marker", map[string]any{PayloadKeyScopeRetirement: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsScopeRetirement(tc.payload); got != tc.want {
				t.Fatalf("IsScopeRetirement(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
	if PayloadKeyScopeRetirement != "scope_retirement" {
		t.Fatalf("PayloadKeyScopeRetirement = %q, want scope_retirement", PayloadKeyScopeRetirement)
	}
}
