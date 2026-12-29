// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

import (
	"slices"
	"testing"
)

// TestNormalizeQueryProfileSupportsOnlyKnownProfiles pins the surviving
// envelope normalizer after the Parse* wrapper deletion: supported
// profiles pass through (trimmed), and every other input, blank
// included, normalizes to the empty profile instead of leaking an
// unsupported value onto the wire.
func TestNormalizeQueryProfileSupportsOnlyKnownProfiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want QueryProfile
	}{
		{name: "lightweight", raw: "local_lightweight", want: ProfileLocalLightweight},
		{name: "authoritative", raw: "local_authoritative", want: ProfileLocalAuthoritative},
		{name: "full stack", raw: "local_full_stack", want: ProfileLocalFullStack},
		{name: "production", raw: "production", want: ProfileProduction},
		{name: "padded supported", raw: "  production  ", want: ProfileProduction},
		{name: "empty", raw: "", want: ""},
		{name: "blank", raw: "   ", want: ""},
		{name: "retired backend name", raw: "nornicdb", want: ""},
		{name: "unknown suffix", raw: "production_eu", want: ""},
		{name: "case sensitive", raw: "PRODUCTION", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := NormalizeQueryProfile(tc.raw); got != tc.want {
				t.Fatalf("NormalizeQueryProfile(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// TestAppendReasonTrimsDeduplicatesAndSkipsBlank pins the reason-list
// contract envelope builders rely on: reasons are stored trimmed, a
// repeat of an existing reason is a no-op, and blank reasons never
// enter the list.
func TestAppendReasonTrimsDeduplicatesAndSkipsBlank(t *testing.T) {
	t.Parallel()

	reasons := AppendReason(nil, "  stale graph  ")
	reasons = AppendReason(reasons, "stale graph")
	reasons = AppendReason(reasons, "   ")
	reasons = AppendReason(reasons, "partial coverage")

	want := []string{"stale graph", "partial coverage"}
	if !slices.Equal(reasons, want) {
		t.Fatalf("AppendReason chain = %q, want %q", reasons, want)
	}
	if got := AppendReason(nil, ""); got != nil {
		t.Fatalf("AppendReason(nil, blank) = %q, want nil", got)
	}
}

// TestNonEmptyStringsTrimsAndDropsBlank pins the slice hygiene helper:
// surviving values are trimmed in order, blank entries are dropped,
// and an empty input returns nil rather than an empty slice.
func TestNonEmptyStringsTrimsAndDropsBlank(t *testing.T) {
	t.Parallel()

	if got := NonEmptyStrings(nil); got != nil {
		t.Fatalf("NonEmptyStrings(nil) = %q, want nil", got)
	}
	if got := NonEmptyStrings([]string{"", "  "}); len(got) != 0 {
		t.Fatalf("NonEmptyStrings(all blank) = %q, want empty", got)
	}
	got := NonEmptyStrings([]string{"  alpha ", "", "beta", "  gamma"})
	want := []string{"alpha", "beta", "gamma"}
	if !slices.Equal(got, want) {
		t.Fatalf("NonEmptyStrings = %q, want %q", got, want)
	}
}
