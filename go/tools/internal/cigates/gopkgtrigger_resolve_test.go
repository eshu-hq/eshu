// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"testing"
)

// TestExtractGoPackageDirsFindsPluginSelfTestPackage pins the #12384 extractor
// behavior: the go-lint gate's local test_command runs `go test .` from
// tools/golangci-lint-eshu, so the extractor must derive that directory as a
// Go package the gate runs — otherwise the count this package guards drifts
// from the registry it checks.
func TestExtractGoPackageDirsFindsPluginSelfTestPackage(t *testing.T) {
	t.Parallel()

	got := extractGoPackageDirs("cd tools/golangci-lint-eshu && go test -count=1 .")
	if len(got) != 1 {
		t.Fatalf("extractGoPackageDirs(plugin self-test) = %v, want one package", got)
	}
	if got[0].dir != "tools/golangci-lint-eshu" || got[0].recursive {
		t.Fatalf("extractGoPackageDirs(plugin self-test) = %+v, want dir tools/golangci-lint-eshu non-recursive", got[0])
	}
}

// TestResolvePackageArgRejectsRepoEscapes pins the escape hatch: package
// arguments resolving outside the repository (or to the root itself, where
// the self-trigger property is vacuous) resolve to nothing.
func TestResolvePackageArgRejectsRepoEscapes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		cwd  string
		arg  string
	}{
		{name: "parent escape", cwd: "", arg: ".."},
		{name: "dotdot prefix escape", cwd: "go/internal", arg: "../../.."},
		{name: "absolute path", cwd: "go", arg: "/abs"},
		{name: "empty resolves to root", cwd: "", arg: ""},
	} {
		if _, ok := resolvePackageArg(tc.cwd, tc.arg); ok {
			t.Errorf("resolvePackageArg(%q, %q) = true, want false (%s)", tc.cwd, tc.arg, tc.name)
		}
	}
}

// TestResolvePackageArgParsesRecursiveSpecs pins the recursive marker: a
// trailing /... marks the derived package recursive while keeping its
// directory.
func TestResolvePackageArgParsesRecursiveSpecs(t *testing.T) {
	t.Parallel()

	got, ok := resolvePackageArg("", "./go/internal/...")
	if !ok {
		t.Fatal("resolvePackageArg(\"\", \"./go/internal/...\") = false, want true")
	}
	if got.dir != "go/internal" || !got.recursive {
		t.Fatalf("resolvePackageArg() = %+v, want dir go/internal recursive", got)
	}
}

// TestJoinRepoRelJoinsAndCleans pins the join semantics the extractor relies
// on: relative elements clean against the base, an empty element keeps the
// base, and an absolute element replaces it (the caller then rejects it as
// outside the repo).
func TestJoinRepoRelJoinsAndCleans(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		base, elem, want string
	}{
		{"go/internal", "x", "go/internal/x"},
		{"go/internal/x", "..", "go/internal"},
		{"go", "", "go"},
		{"go", "/abs", "/abs"},
	} {
		if got := joinRepoRel(tc.base, tc.elem); got != tc.want {
			t.Errorf("joinRepoRel(%q, %q) = %q, want %q", tc.base, tc.elem, got, tc.want)
		}
	}
}
