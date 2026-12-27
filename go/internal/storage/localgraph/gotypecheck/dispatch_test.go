// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph/exactdeadcode"
)

// TestWorkspaceInterfaceDispatchSoundness proves C-P1:
//   - library calling a stdlib interface (io.Writer) with a workspace impl
//   - anonymous-interface assertion in workspace code
//   - interface method value and method expression
//   - type-parameter receiver constrained by an interface
//   - generic concrete type dispatched through an interface
//   - promoted embedded method dispatched through an interface
//   - function-value reference keeping its target live while a same-signature
//     unreferenced function receives NO CALLS edge
func TestWorkspaceInterfaceDispatchSoundness(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/dispatch\n\ngo 1.24\n",
		"lib.go": `package dispatch

import "io"

type myWriter struct{}

func (*myWriter) Write(p []byte) (int, error) { return len(p), nil }

func EmitToWriter(w io.Writer) {
	_, _ = w.Write([]byte("hi"))
}

type pingerImpl struct{}

func (*pingerImpl) Ping() int { return 1 }

func CheckAnon(v any) int {
	if p, ok := v.(interface{ Ping() int }); ok {
		return p.Ping()
	}
	return 0
}

type Greeter interface {
	Greet() string
}

type baseSpeaker struct{}

func (baseSpeaker) Greet() string { return "embedded" }

type promotedGreeter struct {
	baseSpeaker
}

type GenericBox[T any] struct {
	Val T
}

func (GenericBox[T]) Greet() string { return "generic" }

func UseGenericConstraint[T Greeter](g T) string {
	return g.Greet()
}

func TakeMethodValue(g Greeter) func() string {
	return g.Greet
}

func TakeMethodExpr() func(Greeter) string {
	return Greeter.Greet
}

func InstantiateGeneric() Greeter {
	return GenericBox[int]{Val: 7}
}

func livePredicate(s string) bool { return len(s) > 0 }

func deadSameSignature(s string) bool { return s == "" }

func RunPredicate(fn func(string) bool, s string) bool {
	return fn(s)
}

func WirePredicate() bool {
	return RunPredicate(livePredicate, "ok")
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

	wantEdges := []struct {
		src, dst, kind string
	}{
		// 1. Library calling stdlib io.Writer -> workspace *myWriter.Write
		{"lib.go:function:EmitToWriter", "lib.go:method:myWriter.Write", EdgeKindCalls},
		// 2. Anonymous interface assertion -> workspace *pingerImpl.Ping
		{"lib.go:function:CheckAnon", "lib.go:method:pingerImpl.Ping", EdgeKindCalls},
		// 3. Promoted embedded method via interface constraint
		{"lib.go:function:UseGenericConstraint", "lib.go:method:baseSpeaker.Greet", EdgeKindCalls},
		// 4. Generic concrete type via interface constraint
		{"lib.go:function:UseGenericConstraint", "lib.go:method:GenericBox.Greet", EdgeKindCalls},
		// 5. Interface method value -> concrete targets (REFERENCES)
		{"lib.go:function:TakeMethodValue", "lib.go:method:baseSpeaker.Greet", EdgeKindReferences},
		{"lib.go:function:TakeMethodValue", "lib.go:method:GenericBox.Greet", EdgeKindReferences},
		// 6. Interface method expression -> concrete targets (REFERENCES)
		{"lib.go:function:TakeMethodExpr", "lib.go:method:baseSpeaker.Greet", EdgeKindReferences},
		{"lib.go:function:TakeMethodExpr", "lib.go:method:GenericBox.Greet", EdgeKindReferences},
		// 7. Function-value reference keeps livePredicate live
		{"lib.go:function:WirePredicate", "lib.go:function:livePredicate", EdgeKindReferences},
	}
	for _, w := range wantEdges {
		if !hasEdge(res.Edges, w.src, w.dst, w.kind) {
			t.Errorf("missing edge %s -[%s]-> %s\nall edges: %+v", w.src, w.kind, w.dst, res.Edges)
		}
	}

	// Same-signature unreferenced function must NOT get a spurious CHA CALLS edge.
	if hasAnyIncomingEdgeKind(res.Edges, "lib.go:function:deadSameSignature", EdgeKindCalls) {
		t.Errorf("deadSameSignature received spurious CALLS edge (CHA signature bleed); edges=%+v", res.Edges)
	}
}

// TestGenericFunctionsInMainBinaryPreserveInterfaceDispatch proves P0-1:
// generic functions instantiated inside a package main binary (including deep
// generic call chains and type-parameter receivers) must emit interface
// dispatch edges to concrete targets so exactdeadcode never falsely certifies
// reachable implementations as dead.
func TestGenericFunctionsInMainBinaryPreserveInterfaceDispatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/genericmain\n\ngo 1.24\n",
		"main.go": `package main

type greeter interface {
	greet() string
}

type english struct{}

func (english) greet() string { return "hi" }

type spanish struct{}

func (spanish) greet() string { return "hola" }

func d[T any](g greeter) string { return g.greet() }
func c[T any](g greeter) string { return d[T](g) }
func b[T any](g greeter) string { return c[T](g) }
func a[T any](g greeter) string { return b[T](g) }

func runTP[G greeter](g G) string { return g.greet() }

func main() {
	_ = a[int](english{})
	_ = runTP(spanish{})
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
	if !hasEdge(res.Edges, "main.go:function:d", "main.go:method:english.greet", EdgeKindCalls) {
		t.Errorf("missing CALLS edge d -> english.greet; edges=%+v", res.Edges)
	}
	if !hasEdge(res.Edges, "main.go:function:runTP", "main.go:method:spanish.greet", EdgeKindCalls) {
		t.Errorf("missing CALLS edge runTP -> spanish.greet; edges=%+v", res.Edges)
	}

	snap := buildExactDeadCodeSnapshotForTest(t, dir, res)
	report := exactdeadcode.Evaluate(snap, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact {
		t.Fatalf("Truth.Level = %q (blockers=%+v), want exact", report.Truth.Level, report.Analysis.ObservedBlockers)
	}
	if len(report.Dead) != 0 {
		t.Fatalf("expected 0 dead symbols in generic main binary, got %+v", report.Dead)
	}
}

// TestAnalyzePostLoadCancellationFailsClosed proves C-P1 cancellation clause:
// when ctx expires after packages.Load completes, analyzeModule aborts cleanly,
// clears covered files for that module, increments Stats.TimedOutModules, and
// records BlockerTypecheckError for every file in that module.
func TestAnalyzePostLoadCancellationFailsClosed(t *testing.T) {
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/cancel\n\ngo 1.24\n",
		"main.go": `package main

func helper() {}
func main()   { helper() }
`,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	prevHook := afterPackagesLoadHook
	afterPackagesLoadHook = func() {
		cancel()
	}
	defer func() {
		afterPackagesLoadHook = prevHook
	}()

	res, err := Analyze(ctx, Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned unexpected fatal error on post-load cancel: %v", err)
	}
	if len(res.CoveredFiles) != 0 {
		t.Fatalf("CoveredFiles = %v, want empty on timed-out/canceled module", res.CoveredFiles)
	}
	if res.Stats.TimedOutModules != 1 {
		t.Fatalf("Stats.TimedOutModules = %d, want 1", res.Stats.TimedOutModules)
	}
	foundBlocker := false
	for _, b := range res.Blockers {
		if b.Path == "main.go" && b.Kind == BlockerTypecheckError {
			foundBlocker = true
		}
	}
	if !foundBlocker {
		t.Fatalf("expected BlockerTypecheckError for main.go, got %+v", res.Blockers)
	}
}
