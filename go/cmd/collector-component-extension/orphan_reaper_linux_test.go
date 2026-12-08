// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build linux

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
)

// subreaperChildEnv marks a re-executed test binary hosting exactly one
// subreaper test, isolated from every other test in this package.
const subreaperChildEnv = "ESHU_COMPONENT_EXTENSION_SUBREAPER_TEST_CHILD"

// inIsolatedSubreaperProcess reports whether the caller is the isolated child
// and should run its test body. In the parent it re-executes the test binary
// for t.Name() alone, relays the child's pass or failure, and returns false.
//
// PR_SET_CHILD_SUBREAPER is process-wide and permanent, so enabling it in the
// shared test binary would make every later test's orphaned grandchildren
// reparent to the test process as unreaped zombies. A test that asserts an
// exact reap count must therefore own the whole process.
//
// The child never relays a skip: this file builds on Linux only, and a
// PR_SET_CHILD_SUBREAPER failure is fatal in the child, so any child problem
// surfaces through the err branch below.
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
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if len(zombieChildrenOfSelf(t)) > 0 {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for abandoned grandchild to become a zombie")
		case <-ticker.C:
		}
	}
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
	if !inIsolatedSubreaperProcess(t) {
		return
	}
	// PR_SET_CHILD_SUBREAPER is unprivileged and universally available on
	// Linux CI kernels, so an enable failure is a real defect, not an
	// environment gap: fail hard rather than silently skipping, because a
	// skip would hide exactly the regression this test exists to catch.
	if err := runtimecfg.EnableChildSubreaper(nil); err != nil {
		t.Fatalf("EnableChildSubreaper() error = %v, want nil on Linux", err)
	}
	spawnAbandonedGrandchild(t)

	r := runtimecfg.NewOrphanReaper(0, time.Second, nil)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	reaped := 0
	timedOut := false
	for reaped == 0 && !timedOut {
		reaped += r.ScanOnce()
		if reaped == 0 {
			select {
			case <-deadline.C:
				timedOut = true
			case <-ticker.C:
			}
		}
	}
	if reaped != 1 {
		t.Fatalf("ScanOnce() reaped %d zombies, want exactly 1", reaped)
	}
	if rest := zombieChildrenOfSelf(t); len(rest) != 0 {
		t.Fatalf("zombieChildrenOfSelf() = %v after reap, want none", rest)
	}
}
