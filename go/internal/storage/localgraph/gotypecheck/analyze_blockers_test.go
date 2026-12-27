// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestAnalyzeUncompiledBuildTagAndGracefulTypecheckError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/mixed\n\ngo 1.24\n",
		"ok/ok.go": `package ok

func Clean() int { return 1 }
`,
		"ok/tagged.go": `//go:build eshu_never_enabled_tag

package ok

func TaggedOnly() {}
`,
		"broken/bad.go": `package broken

func Bad() {
	_ = undefinedSymbol
}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze must degrade gracefully on typecheck errors, got err: %v", err)
	}

	if !slices.Contains(res.CoveredFiles, "ok/ok.go") {
		t.Fatalf("expected ok/ok.go in CoveredFiles, got %v", res.CoveredFiles)
	}
	if slices.Contains(res.CoveredFiles, "ok/tagged.go") {
		t.Fatalf("build-tagged excluded file ok/tagged.go must not be in CoveredFiles")
	}
	if slices.Contains(res.CoveredFiles, "broken/bad.go") {
		t.Fatalf("errored file broken/bad.go must not be in CoveredFiles")
	}
	if len(res.ModuleErrors) == 0 {
		t.Fatalf("expected ModuleErrors for broken package")
	}
	if res.Stats.PackagesFailed == 0 {
		t.Fatalf("expected Stats.PackagesFailed > 0, got %+v", res.Stats)
	}

	hasBuildTagBlocker := false
	hasTypecheckBlocker := false
	for _, b := range res.Blockers {
		if b.Path == "ok/tagged.go" && b.Kind == BlockerUncompiledBuildTag {
			hasBuildTagBlocker = true
		}
		if b.Path == "broken/bad.go" && b.Kind == BlockerTypecheckError {
			hasTypecheckBlocker = true
		}
	}
	if !hasBuildTagBlocker {
		t.Errorf("missing %s blocker on ok/tagged.go; blockers=%+v", BlockerUncompiledBuildTag, res.Blockers)
	}
	if !hasTypecheckBlocker {
		t.Errorf("missing %s blocker on broken/bad.go; blockers=%+v", BlockerTypecheckError, res.Blockers)
	}
}

func TestAnalyzeNoGoModFallback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"orphan.go": `package orphan

import "reflect"

func UseReflect(v any) any { return reflect.TypeOf(v) }
`,
		"clean.go": `package orphan

func Clean() {}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze without go.mod must not return error, got: %v", err)
	}
	if len(res.CoveredFiles) != 0 {
		t.Fatalf("expected 0 CoveredFiles without go.mod, got %v", res.CoveredFiles)
	}
	if res.Stats.ModulesFound != 0 {
		t.Fatalf("expected ModulesFound=0, got %d", res.Stats.ModulesFound)
	}

	var sawReflect, sawMissingOrphan, sawMissingClean bool
	for _, b := range res.Blockers {
		switch {
		case b.Path == "orphan.go" && b.Kind == BlockerReflectUsage:
			sawReflect = true
		case b.Path == "orphan.go" && b.Kind == BlockerMissingCompilerCoverage:
			sawMissingOrphan = true
		case b.Path == "clean.go" && b.Kind == BlockerMissingCompilerCoverage:
			sawMissingClean = true
		}
	}
	if !sawReflect || !sawMissingOrphan || !sawMissingClean {
		t.Fatalf("expected reflect + missing_compiler_coverage blockers, got %+v", res.Blockers)
	}
}

func TestAnalyzeEndToEndEncodingReflectionPositiveAndNegative(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/enc\n\ngo 1.24\n",
		"tagged/tagged.go": `package tagged

import "encoding/json"

type Payload struct {
	ID string ` + "`json:\"id\"`" + `
}

func Encode(p Payload) ([]byte, error) { return json.Marshal(p) }
`,
		"untagged/untagged.go": `package untagged

import "encoding/json"

func IsValid(b []byte) bool { return json.Valid(b) }
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}

	var sawTagged, sawUntagged bool
	for _, b := range res.Blockers {
		if b.Kind == BlockerEncodingReflection && b.Path == "tagged/tagged.go" {
			sawTagged = true
		}
		if b.Kind == BlockerEncodingReflection && b.Path == "untagged/untagged.go" {
			sawUntagged = true
		}
	}
	if !sawTagged {
		t.Fatalf("expected encoding_reflection on tagged/tagged.go; blockers=%+v", res.Blockers)
	}
	if sawUntagged {
		t.Fatalf("untagged/untagged.go must not emit encoding_reflection; blockers=%+v", res.Blockers)
	}
}

func TestAnalyzeIndirectFunctionValueAndModeledRouters(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	chiStub := filepath.Join(base, "chi_stub")
	ctrlStub := filepath.Join(base, "ctrl_stub")
	worktree := filepath.Join(base, "worktree")

	writeFiles(t, chiStub, map[string]string{
		"go.mod": "module github.com/go-chi/chi/v5\n\ngo 1.24\n",
		"chi.go": `package chi

type Router struct{}

func NewRouter() *Router { return &Router{} }

func (r *Router) Get(pattern string, fn func()) {}
`,
	})
	writeFiles(t, ctrlStub, map[string]string{
		"go.mod": "module sigs.k8s.io/controller-runtime\n\ngo 1.24\n",
		"ctrl.go": `package ctrl

import "context"

type Request struct{}
type Result struct{}
type Manager interface{}

type Reconciler interface {
	Reconcile(context.Context, Request) (Result, error)
}
`,
	})
	writeFiles(t, worktree, map[string]string{
		"go.mod": "module example.com/routers\n\ngo 1.24\n\n" +
			"require (\n\tgithub.com/go-chi/chi/v5 v5.0.0\n\tsigs.k8s.io/controller-runtime v0.0.0\n)\n\n" +
			"replace (\n\tgithub.com/go-chi/chi/v5 => " + chiStub + "\n\tsigs.k8s.io/controller-runtime => " + ctrlStub + "\n)\n",
		"main.go": `package main

import (
	"context"

	"github.com/go-chi/chi/v5"
	ctrl "sigs.k8s.io/controller-runtime"
)

func indirectTarget() {}

func chiHandler() {}

type myReconciler struct{}

func (*myReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, nil
}

func (*myReconciler) SetupWithManager(mgr ctrl.Manager) error { return nil }

func main() {
	fn := indirectTarget
	fn()
	r := chi.NewRouter()
	r.Get("/items", chiHandler)
}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: worktree})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}
	if !hasEdge(res.Edges, "main.go:function:main", "main.go:function:indirectTarget", EdgeKindCalls) {
		t.Errorf("expected indirect CALLS main -> indirectTarget; edges=%+v", res.Edges)
	}
	if !hasEdge(res.Edges, "main.go:function:main", "main.go:function:indirectTarget", EdgeKindReferences) {
		t.Errorf("expected REFERENCES main -> indirectTarget; edges=%+v", res.Edges)
	}
	if !hasRoot(res.Roots, "main.go:function:chiHandler", "http_and_rpc_roots", "go.chi_route_handler") {
		t.Errorf("missing chi route handler root; roots=%+v", res.Roots)
	}
	if !hasRoot(res.Roots, "main.go:method:myReconciler.Reconcile", "framework_callback_roots", "go.controller_runtime_callback") {
		t.Errorf("missing controller-runtime Reconcile root; roots=%+v", res.Roots)
	}
	if !hasRoot(res.Roots, "main.go:method:myReconciler.SetupWithManager", "framework_callback_roots", "go.controller_runtime_callback") {
		t.Errorf("missing controller-runtime SetupWithManager root; roots=%+v", res.Roots)
	}
}

func TestAnalyzeEndToEndSoundnessBlockers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/blockers\n\ngo 1.24\n",
		"clean/clean.go": `package clean

func Safe() int { return 1 }
`,
		"refl/refl.go": `package refl

import "reflect"

func TypeName(v any) string { return reflect.TypeOf(v).String() }
`,
		"uns/uns.go": `package uns

import "unsafe"

func Size() uintptr { return unsafe.Sizeof(int(0)) }
`,
		"tmpl/tmpl.go": `package tmpl

import "text/template"

func Parse(s string) (*template.Template, error) { return template.New("t").Parse(s) }
`,
		"emb/emb.go": `package emb

import _ "embed"

//go:embed data.txt
var Data string
`,
		"emb/data.txt": "hello\n",
		"cgofile/cgofile.go": `package cgofile

import "C"

func Native() {}
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}

	wantBlockers := map[string]string{
		"refl/refl.go":       BlockerReflectUsage,
		"uns/uns.go":         BlockerUnsafeUsage,
		"tmpl/tmpl.go":       BlockerTemplateDispatch,
		"emb/emb.go":         BlockerGoEmbed,
		"cgofile/cgofile.go": BlockerCgoUsage,
	}
	for path, wantKind := range wantBlockers {
		found := false
		for _, b := range res.Blockers {
			if b.Path == path && b.Kind == wantKind {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing blocker %s on %s; blockers=%+v", wantKind, path, res.Blockers)
		}
	}
	for _, b := range res.Blockers {
		if b.Path == "clean/clean.go" {
			t.Errorf("clean/clean.go must not have blockers, got %+v", b)
		}
	}
}
