// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func hasEdge(edges []Edge, sourceUID, targetUID, kind string) bool {
	for _, e := range edges {
		if e.SourceUID == sourceUID && e.TargetUID == targetUID && e.EdgeKind == kind {
			return true
		}
	}
	return false
}

func hasAnyIncomingEdgeKind(edges []Edge, targetUID, kind string) bool {
	for _, e := range edges {
		if e.TargetUID == targetUID && e.EdgeKind == kind {
			return true
		}
	}
	return false
}

func hasRoot(roots []RootHint, uid, category, kind string) bool {
	for _, r := range roots {
		if r.UID == uid && r.Category == category && r.Kind == kind {
			return true
		}
	}
	return false
}

func TestAnalyzeDirectCrossPkgGenericsPromotedAndVarInit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.24\n",
		"lib/lib.go": `package lib

type Base struct{}

func (Base) Promoted() int { return 42 }

type Outer struct {
	Base
}

type Box[T any] struct {
	Val T
}

func (b *Box[T]) Get() T { return b.Val }

func GenericHelper[T any](v T) T { return v }

func CrossPkg() int { return 7 }
`,
		"main.go": `package main

import "example.com/app/lib"

var initCallback = varInitTarget

func varInitTarget() {}

func directHelper() int { return lib.CrossPkg() }

func main() {
	_ = directHelper()
	var o lib.Outer
	_ = o.Promoted()
	b := &lib.Box[int]{Val: 1}
	_ = b.Get()
	_ = lib.GenericHelper[string]("hi")
	initCallback()
}
`,
	})

	res, err := Analyze(context.Background(), Options{
		WorktreeRoot: dir,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}
	if !slices.Equal(res.CoveredFiles, []string{"lib/lib.go", "main.go"}) {
		t.Fatalf("CoveredFiles = %v, want [lib/lib.go main.go]", res.CoveredFiles)
	}

	checks := []struct {
		src, dst, kind string
	}{
		{"main.go:function:main", "main.go:function:directHelper", EdgeKindCalls},
		{"main.go:function:directHelper", "lib/lib.go:function:CrossPkg", EdgeKindCalls},
		{"main.go:function:main", "lib/lib.go:method:Base.Promoted", EdgeKindCalls},
		{"main.go:function:main", "lib/lib.go:method:Box.Get", EdgeKindCalls},
		{"main.go:function:main", "lib/lib.go:function:GenericHelper", EdgeKindCalls},
		{"file:main.go", "main.go:function:varInitTarget", EdgeKindReferences},
	}
	for _, c := range checks {
		if !hasEdge(res.Edges, c.src, c.dst, c.kind) {
			t.Errorf("missing edge %s -[%s]-> %s\nall edges: %+v", c.src, c.kind, c.dst, res.Edges)
		}
	}
	if !hasRoot(res.Roots, "main.go:function:main", "language_entrypoints", "go.main_function") {
		t.Errorf("missing main root hint in %+v", res.Roots)
	}
}

func TestAnalyzeInterfaceDispatchAndBlankImplementsAssertion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/iface\n\ngo 1.24\n",
		"main.go": `package main

type Runner interface {
	Run()
}

type Used struct{}

func (*Used) Run() {}

type Unused struct{}

func (*Unused) Run() {}

var _ Runner = (*Unused)(nil)

func invoke(r Runner) {
	r.Run()
}

func main() {
	invoke(&Used{})
}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}

	// Both concrete types satisfy Runner and emit IMPLEMENTS.
	if !hasEdge(res.Edges, "main.go:struct:Used", "main.go:interface:Runner", EdgeKindImplements) {
		t.Errorf("missing IMPLEMENTS edge for Used; edges=%+v", res.Edges)
	}
	if !hasEdge(res.Edges, "main.go:struct:Unused", "main.go:interface:Runner", EdgeKindImplements) {
		t.Errorf("missing IMPLEMENTS edge for Unused; edges=%+v", res.Edges)
	}

	// Used.Run is called through Runner interface dispatch -> CALLS emitted.
	if !hasEdge(res.Edges, "main.go:function:invoke", "main.go:method:Used.Run", EdgeKindCalls) {
		t.Errorf("missing CALLS edge invoke -> Used.Run; edges=%+v", res.Edges)
	}

	// Unused.Run must NOT receive any CALLS edge (blank assertion var _ Runner = (*Unused)(nil)
	// emits IMPLEMENTS only, never CALLS).
	if hasAnyIncomingEdgeKind(res.Edges, "main.go:method:Unused.Run", EdgeKindCalls) {
		t.Errorf("Unused.Run must not have incoming CALLS edge; edges=%+v", res.Edges)
	}
	if hasEdge(res.Edges, "file:main.go", "main.go:struct:Unused", EdgeKindReferences) {
		t.Errorf("blank var _ Runner = (*Unused)(nil) must not emit file REFERENCES edge; edges=%+v", res.Edges)
	}
}

func TestAnalyzeLibraryInterfaceDispatchUsesCHA(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/libonly\n\ngo 1.24\n",
		"lib.go": `package libonly

type Greeter interface {
	Greet() string
}

type English struct{}

func (English) Greet() string { return "hello" }

func (English) UncalledHelper() {}

func Say(g Greeter) string {
	return g.Greet()
}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if !hasEdge(res.Edges, "lib.go:function:Say", "lib.go:method:English.Greet", EdgeKindCalls) {
		t.Errorf("expected CHA CALLS Say -> English.Greet; edges=%+v", res.Edges)
	}
	if !hasEdge(res.Edges, "lib.go:struct:English", "lib.go:interface:Greeter", EdgeKindImplements) {
		t.Errorf("expected IMPLEMENTS English -> Greeter; edges=%+v", res.Edges)
	}
	if hasAnyIncomingEdgeKind(res.Edges, "lib.go:method:English.UncalledHelper", EdgeKindCalls) {
		t.Errorf("UncalledHelper must not receive CALLS edge; edges=%+v", res.Edges)
	}
}

func TestAnalyzeExternalStdlibInterfaceRootHints(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/extiface\n\ngo 1.24\n",
		"types.go": `package extiface

import "fmt"

type MyErr struct{}

func (MyErr) Error() string { return "boom" }

func (MyErr) String() string { return fmt.Sprintf("err:%d", 1) }

func (MyErr) PlainMethod() {}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if !hasRoot(res.Roots, "types.go:method:MyErr.Error", "framework_callback_roots", "go.stdlib_or_external_interface_method") {
		t.Errorf("missing error.Error root hint; roots=%+v", res.Roots)
	}
	if !hasRoot(res.Roots, "types.go:method:MyErr.String", "framework_callback_roots", "go.stdlib_or_external_interface_method") {
		t.Errorf("missing fmt.Stringer.String root hint; roots=%+v", res.Roots)
	}
	if hasRoot(res.Roots, "types.go:method:MyErr.PlainMethod", "framework_callback_roots", "go.stdlib_or_external_interface_method") {
		t.Errorf("PlainMethod should not be marked as stdlib interface root; roots=%+v", res.Roots)
	}
}

func TestAnalyzeFrameworkAndTestRootHints(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cobraStub := filepath.Join(base, "cobra_stub")
	worktree := filepath.Join(base, "app")

	writeFiles(t, cobraStub, map[string]string{
		"go.mod": "module github.com/spf13/cobra\n\ngo 1.24\n",
		"cobra.go": `package cobra

type Command struct {
	Use  string
	Run  func(cmd *Command, args []string)
	RunE func(cmd *Command, args []string) error
}
`,
	})

	writeFiles(t, worktree, map[string]string{
		"go.mod": "module example.com/srv\n\ngo 1.24\n\nrequire github.com/spf13/cobra v0.0.0\n\nreplace github.com/spf13/cobra => " + cobraStub + "\n",
		"main.go": `package main

import (
	"net/http"

	"github.com/spf13/cobra"
)

func init() {}

func healthHandler(w http.ResponseWriter, r *http.Request) {}

type apiHandler struct{}

func (apiHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {}

func runCLI(cmd *cobra.Command, args []string) error { return nil }

func main() {
	http.HandleFunc("/health", healthHandler)
	srv := &http.Server{Handler: apiHandler{}}
	_ = srv
	cmd := &cobra.Command{Use: "app", RunE: runCLI}
	_ = cmd
}
`,
		"main_test.go": `package main

import "testing"

func TestHealth(t *testing.T) {
	healthHandler(nil, nil)
}

func BenchmarkHealth(b *testing.B) {}

func helperNotTest() {}
`,
	})

	res, err := Analyze(context.Background(), Options{
		WorktreeRoot: worktree,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}

	wantRoots := []struct {
		uid, cat, kind string
	}{
		{"main.go:function:main", "language_entrypoints", "go.main_function"},
		{"main.go:function:init", "language_entrypoints", "go.init_function"},
		{"main.go:function:healthHandler", "http_and_rpc_roots", "go.http_handler"},
		{"main.go:method:apiHandler.ServeHTTP", "http_and_rpc_roots", "go.http_handler"},
		{"main.go:function:runCLI", "cli_command_roots", "go.cobra_command_handler"},
		{"main_test.go:function:TestHealth", "test_roots", "go.test_function"},
		{"main_test.go:function:BenchmarkHealth", "test_roots", "go.benchmark_function"},
	}
	for _, w := range wantRoots {
		if !hasRoot(res.Roots, w.uid, w.cat, w.kind) {
			t.Errorf("missing root hint %+v; got %+v", w, res.Roots)
		}
	}
	if hasRoot(res.Roots, "main_test.go:function:helperNotTest", "test_roots", "go.test_function") {
		t.Errorf("helperNotTest must not be a test root")
	}
	if !hasEdge(res.Edges, "main_test.go:function:TestHealth", "main.go:function:healthHandler", EdgeKindCalls) {
		t.Errorf("missing test CALLS edge TestHealth -> healthHandler; edges=%+v", res.Edges)
	}
}

func TestAnalyzeStrictNodesByPathNeverFabricatesOrphans(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/strict\n\ngo 1.24\n",
		"main.go": `package main

func alpha() {
	beta()
	unindexed()
}

func beta() {}

func unindexed() {}

func main() { alpha() }
`,
	})

	provided := map[string][]NodeSpan{
		"main.go": {
			{UID: "custom-alpha", Path: "main.go", Name: "alpha", Kind: "function", StartLine: 3, EndLine: 6},
			{UID: "custom-beta", Path: "main.go", Name: "beta", Kind: "function", StartLine: 8, EndLine: 8},
			{UID: "custom-main", Path: "main.go", Name: "main", Kind: "function", StartLine: 12, EndLine: 12},
		},
	}

	res, err := Analyze(context.Background(), Options{
		WorktreeRoot: dir,
		NodesByPath:  provided,
	})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if !hasEdge(res.Edges, "custom-alpha", "custom-beta", EdgeKindCalls) {
		t.Fatalf("missing custom-alpha -> custom-beta edge; edges=%+v", res.Edges)
	}
	if !hasEdge(res.Edges, "custom-main", "custom-alpha", EdgeKindCalls) {
		t.Fatalf("missing custom-main -> custom-alpha edge; edges=%+v", res.Edges)
	}
	for _, e := range res.Edges {
		if e.TargetUID == "main.go:function:unindexed" || e.SourceUID == "main.go:function:unindexed" {
			t.Fatalf("strict NodesByPath fabricated orphan UID in edge %+v", e)
		}
	}
}
