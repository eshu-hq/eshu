// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
)

// subreaperChildEnv marks a re-executed test binary hosting exactly one
// subreaper test, isolated from every other test in this package.
const subreaperChildEnv = "ESHU_COMPONENT_EXTENSION_SUBREAPER_TEST_CHILD"

// requireLinuxSubreaper skips tests that need Linux /proc reparenting and
// prctl subreaper semantics. Orphaned grandchildren reparent to init on other
// platforms, so the test process can never observe its own zombies.
func requireLinuxSubreaper(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("orphan zombie reaping needs Linux /proc and subreaper semantics")
	}
}

// inIsolatedSubreaperProcess reports whether the caller is the isolated child
// and should run its test body. In the parent it re-executes the test binary
// for t.Name() alone, relays the child's pass, skip, or failure, and returns
// false.
//
// PR_SET_CHILD_SUBREAPER is process-wide and permanent, so enabling it in the
// shared test binary would make every later test's orphaned grandchildren
// reparent to the test process as unreaped zombies. A test that asserts an
// exact reap count must therefore own the whole process.
func inIsolatedSubreaperProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv(subreaperChildEnv) == "1" {
		return true
	}
	name := t.Name()
	cmd := exec.Command(os.Args[0],
		"-test.run=^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), subreaperChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	switch {
	case err != nil:
		t.Fatalf("isolated %s child failed: %v\n%s", name, err, out)
	case strings.Contains(string(out), "--- PASS: "+name+" ("):
	case strings.Contains(string(out), "--- SKIP: "+name+" ("):
		t.Skipf("isolated %s child skipped:\n%s", name, out)
	default:
		t.Fatalf("isolated child did not run %s:\n%s", name, out)
	}
	return false
}

// zombieChildrenOfSelf lists pids that are zombie children of this process,
// read from /proc. It is the minimal local equivalent of the runtime
// package's unexported scan: the test may only use the exported reaper API
// for reaping, so it needs its own observation path to know when the
// abandoned grandchild has become a reapable zombie.
func zombieChildrenOfSelf(t *testing.T) []int {
	t.Helper()
	self := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("ReadDir(/proc) error = %v", err)
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		paren := strings.LastIndex(string(data), ")")
		if paren < 0 {
			continue
		}
		fields := strings.Fields(string(data)[paren+2:])
		if len(fields) < 2 || fields[0] != "Z" {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid != self {
			continue
		}
		out = append(out, pid)
	}
	return out
}

// spawnAbandonedGrandchild starts a shell that backgrounds a short sleep and
// exits immediately. The sleep grandchild reparents to the test process (once
// it is a subreaper) and, because no os/exec Cmd tracks it, remains an
// unreaped zombie after it exits. It polls until the zombie is observable.
func spawnAbandonedGrandchild(t *testing.T) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 0.5 &")
	if err := cmd.Run(); err != nil {
		t.Fatalf("setup shell Run() error = %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(zombieChildrenOfSelf(t)) > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for abandoned grandchild to become a zombie")
}

// drainOrphans reaps every zombie child older than minAge so one test never
// leaks zombies into the next. It fails the test if anything remains.
func drainOrphans(t *testing.T, minAge time.Duration) {
	t.Helper()
	r := runtimecfg.NewOrphanReaper(minAge, time.Second, nil)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r.ScanOnce()
		if len(zombieChildrenOfSelf(t)) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out draining orphan zombies")
}

// TestOrphanReaperReapsAdoptedZombie proves this binary's reaper wiring can
// reap what detached component grandchildren leave behind: with the process
// registered as a child subreaper (as run() does via StartOrphanReaper), an
// abandoned setsid-style grandchild reparents here and the reaper with a
// zero test minAge reaps exactly it, leaving no remainder. Production uses
// DefaultOrphanReaperMinAge (safe: extensionhost spawns are synchronous
// exec+Wait, so Go reaps tracked children within milliseconds); the zero
// minAge here only keeps the test fast.
func TestOrphanReaperReapsAdoptedZombie(t *testing.T) {
	requireLinuxSubreaper(t)
	if !inIsolatedSubreaperProcess(t) {
		return
	}
	if err := runtimecfg.EnableChildSubreaper(nil); err != nil {
		t.Skipf("PR_SET_CHILD_SUBREAPER unavailable: %v", err)
	}
	spawnAbandonedGrandchild(t)

	r := runtimecfg.NewOrphanReaper(0, time.Second, nil)
	reaped := 0
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && reaped == 0 {
		reaped += r.ScanOnce()
		if reaped == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if reaped != 1 {
		t.Fatalf("ScanOnce() reaped %d zombies, want exactly 1", reaped)
	}
	if rest := zombieChildrenOfSelf(t); len(rest) != 0 {
		t.Fatalf("zombieChildrenOfSelf() = %v after reap, want none", rest)
	}
}

// TestOrphanReaperIgnoresTrackedChildren is the negative control for the
// safety precondition: a normally waited child (reaped by os/exec itself,
// as every extensionhost spawn is) must never be double-reaped or counted.
func TestOrphanReaperIgnoresTrackedChildren(t *testing.T) {
	requireLinuxSubreaper(t)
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
// this test red while the mechanism tests above stay green.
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
