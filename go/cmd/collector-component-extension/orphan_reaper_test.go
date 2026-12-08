// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"testing"
	"time"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
)

// Linux-only mechanism tests (adopted-zombie reap, /proc observation,
// prctl subreaper enablement) live in orphan_reaper_linux_test.go, which the
// _linux filename suffix plus an explicit //go:build line confines to Linux.
// The tests below are platform-neutral and run everywhere: the reaper's
// ScanOnce is a quiet no-op without /proc, so the negative control holds on
// every platform, and the remaining two never touch process state.

// TestOrphanReaperIgnoresTrackedChildren is the negative control for the
// safety precondition: a normally waited child (reaped by os/exec itself,
// as every extensionhost spawn is) must never be double-reaped or counted.
func TestOrphanReaperIgnoresTrackedChildren(t *testing.T) {
	if err := exec.Command("true").Run(); err != nil {
		t.Fatalf("setup true Run() error = %v", err)
	}
	r := runtimecfg.NewOrphanReaper(0, time.Second, nil)
	if got := r.ScanOnce(); got != 0 {
		t.Fatalf("ScanOnce() reaped %d tracked children, want 0", got)
	}
}

// TestOrphanReaperRunStopsOnCancel proves the wiring stops cleanly: the
// background reaper run() starts via StartOrphanReaper is bound to the
// shutdown context, so cancelling that context must stop the scan loop.
func TestOrphanReaperRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtimecfg.NewOrphanReaper(0, 50*time.Millisecond, nil).Run(ctx)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return after context cancel, want clean stop")
	}
}

// TestRunWiresOrphanReaper proves the run() path in this binary registers
// the subreaper before any extensionhost child can spawn: main.go must call
// StartOrphanReaper with the run parent context after the pprof block and
// before OpenPostgresForWorkload. A behavioral seam is not cheap here —
// run() needs Postgres and the full hosted service — and neither reference
// binary (collector-git, ingester) factors a seam helper, so this test pins
// the exact house-pattern call site instead. It parses main.go with
// go/parser into an AST, so a commented-out call cannot pass: comments never
// become CallExpr nodes. Reverting the wiring must turn this test red while
// the Linux mechanism test stays green.
func TestRunWiresOrphanReaper(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("ParseFile(main.go) error = %v (eshu-hq/eshu#12408)", err)
	}
	var runFn *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "run" {
			runFn = fn
			break
		}
	}
	if runFn == nil || runFn.Body == nil {
		t.Fatalf("main.go has no func run; run() must wire the orphan reaper (eshu-hq/eshu#12408)")
	}
	var reaperCalls []*ast.CallExpr
	var openCalls []*ast.CallExpr
	var pprofEnd token.Pos
	var pprofCallPos token.Pos
	ast.Inspect(runFn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.IfStmt:
			found := false
			ast.Inspect(node.Cond, func(c ast.Node) bool {
				id, ok := c.(*ast.Ident)
				if ok && id.Name == "pprofSrv" {
					found = true
					return false
				}
				return true
			})
			if found {
				pprofEnd = node.End()
			}
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if x.Name == "runtimecfg" {
				switch sel.Sel.Name {
				case "StartOrphanReaper":
					reaperCalls = append(reaperCalls, node)
				case "OpenPostgresForWorkload":
					openCalls = append(openCalls, node)
				}
				return true
			}
			if x.Name == "pprofSrv" && (sel.Sel.Name == "Start" || sel.Sel.Name == "Stop") {
				pprofCallPos = node.Pos()
			}
		}
		return true
	})
	if len(reaperCalls) != 1 {
		t.Fatalf("run() must contain exactly one runtimecfg.StartOrphanReaper call, found %d (eshu-hq/eshu#12408)", len(reaperCalls))
	}
	reaper := reaperCalls[0]
	if len(reaper.Args) != 2 {
		t.Fatalf("StartOrphanReaper must take exactly 2 args, got %d (eshu-hq/eshu#12408)", len(reaper.Args))
	}
	for i, want := range []string{"parent", "logger"} {
		id, ok := reaper.Args[i].(*ast.Ident)
		if !ok || id.Name != want {
			t.Fatalf("StartOrphanReaper arg %d must be %q (eshu-hq/eshu#12408)", i, want)
		}
	}
	if len(openCalls) == 0 {
		t.Fatalf("run() must call OpenPostgresForWorkload after the reaper (eshu-hq/eshu#12408)")
	}
	anchor := pprofEnd
	if !anchor.IsValid() {
		anchor = pprofCallPos
	}
	if !anchor.IsValid() {
		t.Fatalf("run() must contain the pprof block anchoring reaper order (eshu-hq/eshu#12408)")
	}
	if !(anchor < reaper.Pos() && reaper.Pos() < openCalls[0].Pos()) {
		t.Fatalf("run() order must be pprof block end (%s) < StartOrphanReaper (%s) < OpenPostgresForWorkload (%s) so adoption precedes any child spawn (eshu-hq/eshu#12408)",
			fset.Position(anchor), fset.Position(reaper.Pos()), fset.Position(openCalls[0].Pos()))
	}
}
