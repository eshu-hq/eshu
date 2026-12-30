// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
)

// TestParseOptionsRejectsUnknownFlag pins the flag-parse error passthrough:
// an unknown CLI flag fails before any default is derived.
func TestParseOptionsRejectsUnknownFlag(t *testing.T) {
	t.Parallel()

	if _, err := parseOptions([]string{"-no-such-flag"}, io.Discard); err == nil {
		t.Fatal("parseOptions(-no-such-flag) = nil, want a flag parse error")
	}
}

// TestParseOptionsRejectsBlankRepoRoot pins the required repo-root guard:
// whitespace-only input is not a usable repository root.
func TestParseOptionsRejectsBlankRepoRoot(t *testing.T) {
	t.Parallel()

	_, err := parseOptions([]string{"-repo-root", "   "}, io.Discard)
	if err == nil {
		t.Fatal("parseOptions(-repo-root \"   \") = nil, want -repo-root is required")
	}
	if !strings.Contains(err.Error(), "-repo-root is required") {
		t.Fatalf("parseOptions error = %q, want it to name -repo-root", err)
	}
}

// TestParseOptionsDefaultsOutUnderRepoRoot pins the generated-output default:
// with no -out, the adapter lands next to the envelope package it feeds.
func TestParseOptionsDefaultsOutUnderRepoRoot(t *testing.T) {
	t.Parallel()

	opts, err := parseOptions(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(nil) error = %v", err)
	}
	// The default -repo-root is ../.. (repository root from go/tools), so
	// the default output descends from there.
	want := filepath.Join("..", "..", "go", "internal", "facts", "envelope", "adapter_generated.go")
	if opts.out != want {
		t.Fatalf("parseOptions(nil).out = %q, want %q", opts.out, want)
	}
}
