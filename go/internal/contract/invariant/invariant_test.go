// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
)

func mustNotReport(t *testing.T) ViolationReporter {
	t.Helper()
	return func(name string, attrs ...any) {
		t.Fatalf("violation reporter called for passing check %q", name)
	}
}

func panicText(r any) string {
	return fmt.Sprintf("%v", r)
}

func TestAlwaysPassIsNoOp(t *testing.T) {
	t.Parallel()
	SetViolationReporter(mustNotReport(t))
	defer SetViolationReporter(nil)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Always(true, ...) panicked: %v", r)
		}
	}()
	Always(true, Name("invariant.test_pass"), "attempt_count", 3)
}

func TestNeverPassIsNoOp(t *testing.T) {
	t.Parallel()
	SetViolationReporter(mustNotReport(t))
	defer SetViolationReporter(nil)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Never(false, ...) panicked: %v", r)
		}
	}()
	Never(false, Name("invariant.test_pass"), "attempt_count", 3)
}

func TestAlwaysViolationPanicsInTest(t *testing.T) {
	t.Parallel()
	defer SetViolationReporter(nil)

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("Always(false, ...) did not panic under go test")
			return
		}
		if !strings.Contains(panicText(r), "repositoryidentity.canonical_remote_key_valid") {
			t.Fatalf("panic %q does not name the invariant", panicText(r))
		}
	}()
	Always(false, NameRepositoryIdentityCanonicalRemoteKeyValid, "previous", 4, "next", 4)
}

func TestNeverViolationPanicsInTest(t *testing.T) {
	t.Parallel()
	defer SetViolationReporter(nil)

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("Never(true, ...) did not panic under go test")
			return
		}
		if !strings.Contains(panicText(r), "invariant.test_never") {
			t.Fatalf("panic %q does not name the invariant", panicText(r))
		}
	}()
	Never(true, Name("invariant.test_never"))
}

func TestViolationProdPathReportsWithoutPanic(t *testing.T) {
	if invariantBuildTag {
		t.Skip("prod path unreachable under -tags=invariants: violations always panic")
	}
	prodPathForTest.Store(true)
	defer prodPathForTest.Store(false)
	defer SetViolationReporter(nil)

	var calls atomic.Int64
	var gotName atomic.Value
	SetViolationReporter(func(name string, attrs ...any) {
		calls.Add(1)
		gotName.Store(name)
		if len(attrs) != 2 || attrs[0] != "previous" || attrs[1] != 4 {
			t.Errorf("reporter attrs = %v, want [previous 4]", attrs)
		}
	})

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("prod path panicked: %v", r)
		}
	}()
	Always(false, NameRepositoryIdentityCanonicalRemoteKeyValid, "previous", 4)

	if calls.Load() != 1 {
		t.Fatalf("reporter calls = %d, want 1", calls.Load())
	}
	name, _ := gotName.Load().(string)
	if name != "repositoryidentity.canonical_remote_key_valid" {
		t.Fatalf("reporter name = %q, want invariant name", name)
	}
}

func TestViolationProdPathWithoutReporterLogsOnly(t *testing.T) {
	if invariantBuildTag {
		t.Skip("prod path unreachable under -tags=invariants: violations always panic")
	}
	prodPathForTest.Store(true)
	defer prodPathForTest.Store(false)
	SetViolationReporter(nil)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("prod path without reporter panicked: %v", r)
		}
	}()
	Never(true, Name("invariant.test_no_reporter"))
}

func TestSetViolationReporterNilClears(t *testing.T) {
	if invariantBuildTag {
		t.Skip("prod path unreachable under -tags=invariants: violations always panic")
	}
	prodPathForTest.Store(true)
	defer prodPathForTest.Store(false)
	defer SetViolationReporter(nil)

	called := false
	SetViolationReporter(func(name string, attrs ...any) { called = true })
	SetViolationReporter(nil)
	Always(false, Name("invariant.test_cleared"))
	if called {
		t.Fatal("cleared reporter was still called")
	}
}

func BenchmarkAlwaysPass(b *testing.B) {
	for b.Loop() {
		Always(true, Name("invariant.bench"))
	}
}

func TestViolationProdPathReporterPanicDoesNotPropagate(t *testing.T) {
	if invariantBuildTag {
		t.Skip("prod path unreachable under -tags=invariants: violations always panic")
	}
	prodPathForTest.Store(true)
	defer prodPathForTest.Store(false)
	defer SetViolationReporter(nil)
	SetViolationReporter(func(name string, attrs ...any) { panic("reporter boom") })

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("reporter panic propagated: %v", r)
		}
	}()
	Always(false, Name("invariant.test_reporter_panic"))
}

func TestAlwaysPassMakesNoAllocations(t *testing.T) {
	SetViolationReporter(mustNotReport(t))
	defer SetViolationReporter(nil)
	if n := testing.AllocsPerRun(50, func() {
		Always(true, Name("invariant.test_pass"))
	}); n != 0 {
		t.Fatalf("Always(true, ...) allocated %v times per run, want 0", n)
	}
}
