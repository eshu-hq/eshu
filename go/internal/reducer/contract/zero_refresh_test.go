// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

// TestIsZeroRefresh pins the #12436 zero-refresh payload marker: only a
// boolean true under PayloadKeyZeroRefresh marks a zero-refresh intent, so a
// fact-triggered intent (no key) or a malformed value never takes the probe
// gate.
func TestIsZeroRefresh(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{name: "nil payload", payload: nil, want: false},
		{name: "missing key", payload: map[string]any{"fact_id": "f1"}, want: false},
		{name: "true", payload: map[string]any{PayloadKeyZeroRefresh: true}, want: true},
		{name: "false", payload: map[string]any{PayloadKeyZeroRefresh: false}, want: false},
		{name: "string true is not a marker", payload: map[string]any{PayloadKeyZeroRefresh: "true"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsZeroRefresh(tc.payload); got != tc.want {
				t.Fatalf("IsZeroRefresh(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
	if PayloadKeyZeroRefresh != "zero_refresh" {
		t.Fatalf("PayloadKeyZeroRefresh = %q, want zero_refresh", PayloadKeyZeroRefresh)
	}
}
