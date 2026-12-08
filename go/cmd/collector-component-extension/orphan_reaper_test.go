// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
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
// the exact house-pattern call site instead. Reverting the wiring must turn
// this test red while the Linux mechanism test stays green.
func TestRunWiresOrphanReaper(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("ReadFile(main.go) error = %v", err)
	}
	src := string(raw)
	const call = "runtimecfg.StartOrphanReaper(parent, logger)"
	callIdx := strings.Index(src, call)
	if callIdx < 0 {
		t.Fatalf("main.go lacks %q; run() must wire the orphan reaper (eshu-hq/eshu#12408)", call)
	}
	pprofIdx := strings.Index(src, "pprofSrv.Stop")
	if pprofIdx < 0 || callIdx < pprofIdx {
		t.Fatalf("StartOrphanReaper call must come after the pprof block so adoption precedes any child spawn")
	}
	dbIdx := strings.Index(src, "OpenPostgresForWorkload")
	if dbIdx < 0 || callIdx > dbIdx {
		t.Fatalf("StartOrphanReaper call must come before OpenPostgresForWorkload so adoption precedes any child spawn")
	}
}
