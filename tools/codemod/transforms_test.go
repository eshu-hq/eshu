// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"strings"
	"testing"
)

func rewriteSource(t *testing.T, tr Transform, src string) (string, bool) {
	t.Helper()
	r := &Runner{Transforms: []Transform{tr}}
	path := writeTempGoFile(t, src)
	changed, err := r.RewriteFile(path)
	if err != nil {
		t.Fatalf("RewriteFile: %v", err)
	}
	return readTempGoFile(t, path), changed
}

func TestImportPathRejectsEmptyEndpoints(t *testing.T) {
	t.Parallel()
	for _, tr := range []ImportPath{{Old: "", New: "b"}, {Old: "a", New: ""}, {Old: "a", New: "a"}} {
		if err := tr.check(); err == nil {
			t.Fatalf("ImportPath%+v validated, want an error", tr)
		}
	}
}

func TestRenameCallRejectsEmptySelectors(t *testing.T) {
	t.Parallel()
	path := writeTempGoFile(t, "package sample\n")
	r := &Runner{Transforms: []Transform{
		RenameCall{Pkg: "store", Old: "", New: "OpenHandle"},
	}}
	if _, err := r.RewriteFile(path); err == nil {
		t.Fatal("RewriteFile with an invalid RenameCall succeeded, want an error")
	}
}

func TestRenameCallRewritesSelectorCalls(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	got, changed := rewriteSource(t, tr, `package sample

import "example.test/store"

func F() { store.Open("x") }
`)
	if !changed {
		t.Fatal("RenameCall reported no change, want a rewrite")
	}
	if !strings.Contains(got, "store.OpenHandle(") {
		t.Fatalf("rewritten source misses the renamed call:\n%s", got)
	}
}

func TestRenameCallLeavesOtherPackagesAlone(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	src := `package sample

func F() { other.Open("x") }
`
	got, changed := rewriteSource(t, tr, src)
	if changed {
		t.Fatalf("RenameCall rewrote another package's call:\n%s", got)
	}
}
