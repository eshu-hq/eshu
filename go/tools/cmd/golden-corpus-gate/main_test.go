// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
	"time"
)

// The query phase reads truth from the eshu-api satellite, so the
// api-base-url default and override are the operator contract: the
// default targets the local satellite port, an explicit flag wins, and
// an unknown flag fails closed instead of silently running a phase
// against the wrong surface.
func TestParseFlagsAPIBaseURLDefaultAndOverride(t *testing.T) {
	t.Parallel()

	got, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("parseFlags(nil) error = %v, want nil", err)
	}
	if got.apiBaseURL != "http://localhost:8080" {
		t.Fatalf("default apiBaseURL = %q, want http://localhost:8080", got.apiBaseURL)
	}
	if got.phase != "all" || got.drainTimeout != 10*time.Minute {
		t.Fatalf("defaults phase/drainTimeout = (%q, %s), want (all, 10m)", got.phase, got.drainTimeout)
	}

	got, err = parseFlags([]string{"-api-base-url", "http://127.0.0.1:19090", "-phase", "query"})
	if err != nil {
		t.Fatalf("parseFlags(override) error = %v, want nil", err)
	}
	if got.apiBaseURL != "http://127.0.0.1:19090" || got.phase != "query" {
		t.Fatalf("override apiBaseURL/phase = (%q, %q), want flag values to win", got.apiBaseURL, got.phase)
	}

	if _, err := parseFlags([]string{"-no-such-flag"}); err == nil {
		t.Fatal("parseFlags(unknown flag) error = nil, want fail-closed parse error")
	}
}
