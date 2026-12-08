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

func TestRenameCallSkipsShadowedLocalVariable(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	got, changed := rewriteSource(t, tr, `package sample

import "example.test/store"

type localStore struct{}

func (localStore) Open(string) {}

func F() {
	store.Open("pkg")
	store := localStore{}
	store.Open("local")
}

func G() { store.Open("pkg") }
`)
	if !changed {
		t.Fatal("RenameCall reported no change, want the package calls rewritten")
	}
	if !strings.Contains(got, `store.OpenHandle("pkg")`) {
		t.Fatalf("package calls were not rewritten:\n%s", got)
	}
	if !strings.Contains(got, `store.Open("local")`) {
		t.Fatalf("shadowed local method call was rewritten:\n%s", got)
	}
	// A second pass over the rewritten output must stay a no-op.
	again, changedAgain := rewriteSource(t, tr, got)
	if changedAgain || again != got {
		t.Fatalf("second RenameCall pass changed the output (idempotency lost):\n%s", again)
	}
}

func TestRenameCallSkipsShadowedParameter(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	src := `package sample

import "example.test/store"

type opener interface{ Open(string) }

func F(store opener) { store.Open("local") }
`
	got, changed := rewriteSource(t, tr, src)
	if changed {
		t.Fatalf("RenameCall rewrote a parameter-shadowed call:\n%s", got)
	}
}

func TestRenameCallRequiresMatchingImport(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	src := `package sample

func F() { store.Open("x") }
`
	got, changed := rewriteSource(t, tr, src)
	if changed {
		t.Fatalf("RenameCall rewrote a qualifier no import provides:\n%s", got)
	}
}

func TestRenameCallResolvesImportAlias(t *testing.T) {
	t.Parallel()
	src := `package sample

import st "example.test/store"

func F() { st.Open("x") }
`
	got, changed := rewriteSource(t, RenameCall{Pkg: "st", Old: "Open", New: "OpenHandle"}, src)
	if !changed || !strings.Contains(got, "st.OpenHandle(") {
		t.Fatalf("aliased package call was not rewritten:\n%s", got)
	}
	got, changed = rewriteSource(t, RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}, src)
	if changed {
		t.Fatalf("RenameCall rewrote through the unaliased package name:\n%s", got)
	}
}

func TestRenameCallShadowScopeEndsWithBlock(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	got, changed := rewriteSource(t, tr, `package sample

import "example.test/store"

type localStore struct{}

func (localStore) Open(string) {}

func F() {
	{
		store := localStore{}
		store.Open("local")
	}
	store.Open("pkg")
}
`)
	if !changed {
		t.Fatal("RenameCall reported no change, want the post-block package call rewritten")
	}
	if !strings.Contains(got, `store.OpenHandle("pkg")`) {
		t.Fatalf("package call after the shadowing block was not rewritten:\n%s", got)
	}
	if !strings.Contains(got, `store.Open("local")`) {
		t.Fatalf("shadowed local method call inside the block was rewritten:\n%s", got)
	}
}

func TestRenameCallRewritesInitializerBeforeShadowBinds(t *testing.T) {
	t.Parallel()
	tr := RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"}
	got, changed := rewriteSource(t, tr, `package sample

import "example.test/store"

func F() {
	store := store.Open("pkg")
	_ = store
}
`)
	if !changed || !strings.Contains(got, `store.OpenHandle("pkg")`) {
		t.Fatalf("initializer package call (evaluated before the local binds) was not rewritten:\n%s", got)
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
