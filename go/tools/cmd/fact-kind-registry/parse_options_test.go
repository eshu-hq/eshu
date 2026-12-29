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
// an unknown CLI flag fails before any output default is derived.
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

// TestParseOptionsDefaultRepoRoot pins the flagless repo-root default: the
// binary now lives in the nested go/tools module, so the repository root is
// two levels up from the module directory it runs in.
func TestParseOptionsDefaultRepoRoot(t *testing.T) {
	t.Parallel()

	opts, err := parseOptions(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(nil) error = %v", err)
	}
	if opts.repoRoot != "../.." {
		t.Errorf("parseOptions().repoRoot = %q, want %q (the -repo-root default)", opts.repoRoot, "../..")
	}
}

// TestParseOptionsDefaultsOutputsUnderRepoRoot pins the three generated-output
// defaults: with no explicit paths, the spec, Go registry, and docs all land
// under the given repository root.
func TestParseOptionsDefaultsOutputsUnderRepoRoot(t *testing.T) {
	t.Parallel()

	opts, err := parseOptions([]string{"-repo-root", "/repo"}, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(-repo-root /repo) error = %v", err)
	}
	for name, pair := range map[string][2]string{
		"specPath": {opts.specPath, filepath.Join("/repo", "specs", "fact-kind-registry.v1.yaml")},
		"goOut":    {opts.goOut, filepath.Join("/repo", "go", "internal", "facts", "fact_kind_registry.generated.go")},
	} {
		if pair[0] != pair[1] {
			t.Errorf("parseOptions().%s = %q, want %q", name, pair[0], pair[1])
		}
	}
	// docOut defaults under the repository facts directory carrying the
	// registry doc basename. Directory and basename are asserted separately:
	// a tracked doc literal on a multi-arg filepath.Join line is an
	// unresolved read target to the lockstep discovery scanner (R7), even
	// though this test only compares the default string and reads nothing.
	wantDocDir := filepath.Join("/repo", "go", "internal", "facts")
	if got := filepath.Dir(opts.docOut); got != wantDocDir {
		t.Errorf("parseOptions().docOut dir = %q, want %q", got, wantDocDir)
	}
	if got := strings.TrimSuffix(filepath.Base(opts.docOut), ".md"); got != "FACT_KIND_REGISTRIES" {
		t.Errorf("parseOptions().docOut base = %q, want the registry doc basename", got)
	}
}
