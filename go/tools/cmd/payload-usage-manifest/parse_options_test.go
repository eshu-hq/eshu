// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"io"
	"testing"
)

// TestParseOptionsRejectsUnknownFlag pins the flag-parse error passthrough:
// an unknown CLI flag fails before any mode default is derived.
func TestParseOptionsRejectsUnknownFlag(t *testing.T) {
	t.Parallel()

	if _, err := parseOptions([]string{"-no-such-flag"}, io.Discard); err == nil {
		t.Fatal("parseOptions(-no-such-flag) = nil, want a flag parse error")
	}
}

// TestParseOptionsDefaultsGateMode pins the default mode contract: with no
// flags, the tool gates the manifest against declared schemas from the
// current directory instead of generating.
func TestParseOptionsDefaultsGateMode(t *testing.T) {
	t.Parallel()

	opts, err := parseOptions(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(nil) error = %v", err)
	}
	if opts.mode != "gate" {
		t.Fatalf("parseOptions(nil).mode = %q, want %q", opts.mode, "gate")
	}
	if opts.repoRoot != "." {
		t.Fatalf("parseOptions(nil).repoRoot = %q, want %q", opts.repoRoot, ".")
	}
	if opts.packsDir != "" {
		t.Fatalf("parseOptions(nil).packsDir = %q, want empty default", opts.packsDir)
	}
}

func TestParseOptionsAcceptsPacksDirFlag(t *testing.T) {
	t.Parallel()

	opts, err := parseOptions([]string{"-packs-dir", "/tmp/custom-packs"}, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(-packs-dir) error = %v", err)
	}
	if opts.packsDir != "/tmp/custom-packs" {
		t.Fatalf("opts.packsDir = %q, want %q", opts.packsDir, "/tmp/custom-packs")
	}
}
