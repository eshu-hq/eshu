// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cypherretry "github.com/eshu-hq/eshu/go/internal/storage/cypher/retry"
)

// fullyCapableExecutor implements sourcecypher.Executor, sourcecypher.GroupExecutor, sourcecypher.ProbeExecutor,
// sourcecypher.CountProbeExecutor, and both counted-write seams so
// TestWrapperProbeFollowsGroup can wrap it with every sourcecypher.Executor-decorator type
// in this package and observe which capabilities each wrapper exposes.
type fullyCapableExecutor struct{}

func (fullyCapableExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }

func (fullyCapableExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error { return nil }

func (fullyCapableExecutor) ExecuteProbe(context.Context, sourcecypher.Statement) (bool, error) {
	return true, nil
}

func (fullyCapableExecutor) ExecuteCountProbe(context.Context, sourcecypher.Statement) (int64, error) {
	return 7, nil
}

func (fullyCapableExecutor) ExecuteCountedWrite(context.Context, sourcecypher.Statement) (int64, error) {
	return 7, nil
}

func (fullyCapableExecutor) ExecuteCountedWriteGroup(_ context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	counts := make([]int64, len(stmts))
	for i := range counts {
		counts[i] = 7
	}
	return counts, nil
}

// wrapperProbeFollowsGroupCase names one sourcecypher.Executor-decorator type in this
// package and states whether it is expected to expose sourcecypher.GroupExecutor,
// sourcecypher.ProbeExecutor, sourcecypher.CountProbeExecutor, and the counted-write seams when
// wrapping a fully-capable inner.
type wrapperProbeFollowsGroupCase struct {
	name string
	// build constructs the wrapper around a fully-capable inner and returns
	// it as a plain sourcecypher.Executor, so the test observes capabilities purely
	// through type assertion -- the same mechanism every real caller
	// (EdgeWriter.RetractEdges, canonical writers) uses.
	build func(inner fullyCapableExecutor) sourcecypher.Executor
	// wantGroup, wantProbe, wantCount, and wantCountedWrite state the
	// wrapper's documented intent. The review F7 invariant under test is
	// wantGroup == wantProbe == wantCount == wantCountedWrite for every row:
	// this package's contract (writer.go's sourcecypher.ProbeExecutor and sourcecypher.CountProbeExecutor
	// docs, counted_write.go) requires every wrapper that forwards
	// sourcecypher.GroupExecutor to forward both probe flavors and both counted-write
	// seams the same way, and every wrapper that deliberately hides
	// sourcecypher.GroupExecutor (an execute-only surface) to hide them all too. A
	// wrapper that forwarded sourcecypher.GroupExecutor but not ExecuteCountedWriteGroup
	// would silently downgrade the #10938 code-call write to fail-closed
	// with all tests green.
	wantGroup        bool
	wantProbe        bool
	wantCount        bool
	wantCountedWrite bool
}

// wrapperProbeFollowsGroupCases names every sourcecypher.Executor-decorator type in this
// package this table knows how to construct. TestWrapperProbeFollowsGroup
// checks wantGroup == wantProbe for each row; the separate
// TestWrapperProbeFollowsGroupTableCoversEveryExecuteGroupReceiver test scans
// this package's production source for every ExecuteGroup receiver and
// asserts each one has a row here -- so a decorator can no longer be omitted
// from this table by hand (a full source scan replaces "audited by hand" as
// of #6157's review, which found the hand audit itself has no gate: a NEW
// decorator that forwards ExecuteGroup but not ExecuteProbe would simply be
// absent from this table and this test would stay green).
//
// FaultingExecutor (fault/executor/fault.go) is intentionally NOT in this table: it
// only builds under the ifafaultinjection build tag, so a tag-agnostic test
// in this file cannot reference it. Its own Probe-follows-Group invariant is
// asserted directly in fault/executor/probe_test.go (same build tag); the
// coverage scan below skips any file gated behind that tag, so this
// exclusion cannot silently reappear for a future non-tag-gated type.
var wrapperProbeFollowsGroupCases = []wrapperProbeFollowsGroupCase{
	{
		name: "BackpressureExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return sourcecypher.NewBackpressureExecutor(inner, 4, nil)
		},
		wantGroup:        true,
		wantProbe:        true,
		wantCount:        true,
		wantCountedWrite: true,
	},
	{
		name: "ExecuteOnlyBackpressureExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return sourcecypher.ExecuteOnlyBackpressureExecutor(sourcecypher.NewBackpressureExecutor(inner, 4, nil))
		},
		wantGroup:        false,
		wantProbe:        false,
		wantCount:        false,
		wantCountedWrite: false,
	},
	{
		name: "ExecuteOnlyExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return sourcecypher.ExecuteOnlyExecutor{Inner: inner}
		},
		wantGroup:        false,
		wantProbe:        false,
		wantCount:        false,
		wantCountedWrite: false,
	},
	{
		name: "InstrumentedExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return &sourcecypher.InstrumentedExecutor{Inner: inner}
		},
		wantGroup:        true,
		wantProbe:        true,
		wantCount:        true,
		wantCountedWrite: true,
	},
	{
		name: "RetryingExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return &cypherretry.RetryingExecutor{Inner: inner}
		},
		wantGroup:        true,
		wantProbe:        true,
		wantCount:        true,
		wantCountedWrite: true,
	},
	{
		name: "TimeoutExecutor",
		build: func(inner fullyCapableExecutor) sourcecypher.Executor {
			return sourcecypher.TimeoutExecutor{Inner: inner}
		},
		wantGroup:        true,
		wantProbe:        true,
		wantCount:        true,
		wantCountedWrite: true,
	},
}

// TestWrapperProbeFollowsGroup is the static guard for the #5998 review F1
// bug class: sourcecypher.InstrumentedExecutor forwarded sourcecypher.GroupExecutor but not
// sourcecypher.ProbeExecutor, which let the reducer's real backpressure-gated chain still
// type-assert as sourcecypher.ProbeExecutor at the top (every sourcecypher.BackpressureExecutor always
// implements the method) while the capability silently died at
// sourcecypher.InstrumentedExecutor in the middle -- undetectable by any single
// isolated wrapper's own unit tests. It checks wantGroup == wantProbe for
// every row in wrapperProbeFollowsGroupCases, so a future wrapper that
// forwards one capability but not the other fails HERE instead of shipping
// silently inert.
func TestWrapperProbeFollowsGroup(t *testing.T) {
	t.Parallel()

	for _, tc := range wrapperProbeFollowsGroupCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wrapped := tc.build(fullyCapableExecutor{})
			_, gotGroup := wrapped.(sourcecypher.GroupExecutor)
			_, gotProbe := wrapped.(sourcecypher.ProbeExecutor)
			_, gotCount := wrapped.(sourcecypher.CountProbeExecutor)
			_, gotCountedWrite := wrapped.(sourcecypher.CountedWriteExecutor)
			_, gotCountedWriteGroup := wrapped.(sourcecypher.CountedWriteGroupExecutor)

			if gotGroup != gotProbe || gotProbe != gotCount || gotCount != gotCountedWrite || gotCountedWrite != gotCountedWriteGroup {
				t.Fatalf("%s: sourcecypher.GroupExecutor=%v, sourcecypher.ProbeExecutor=%v, sourcecypher.CountProbeExecutor=%v, sourcecypher.CountedWriteExecutor=%v, sourcecypher.CountedWriteGroupExecutor=%v -- Probe-follows-Group violated (writer.go's sourcecypher.ProbeExecutor and sourcecypher.CountProbeExecutor docs plus counted_write.go require these to match)", tc.name, gotGroup, gotProbe, gotCount, gotCountedWrite, gotCountedWriteGroup)
			}
			if gotGroup != tc.wantGroup {
				t.Errorf("%s: sourcecypher.GroupExecutor exposed = %v, want %v", tc.name, gotGroup, tc.wantGroup)
			}
			if gotProbe != tc.wantProbe {
				t.Errorf("%s: sourcecypher.ProbeExecutor exposed = %v, want %v", tc.name, gotProbe, tc.wantProbe)
			}
			if gotCount != tc.wantCount {
				t.Errorf("%s: sourcecypher.CountProbeExecutor exposed = %v, want %v", tc.name, gotCount, tc.wantCount)
			}
			if gotCountedWrite != tc.wantCountedWrite || gotCountedWriteGroup != tc.wantCountedWrite {
				t.Errorf("%s: counted-write exposed = (%v, %v), want %v", tc.name, gotCountedWrite, gotCountedWriteGroup, tc.wantCountedWrite)
			}
		})
	}
}

// executeGroupReceiverPattern matches a top-level `func (recv [*]Type)
// ExecuteGroup(` method declaration and captures the receiver's type name
// (stripping any pointer `*`). The receiver's variable name is optional --
// Go permits an unnamed receiver (`func (Type) Method()`, the exact shape
// this file's own fullyCapableExecutor test fixture uses), and a pattern
// that assumed a name was present would silently miss a real decorator
// written the same way.
var executeGroupReceiverPattern = regexp.MustCompile(`(?m)^func \((?:[A-Za-z_][A-Za-z0-9_]* )?\*?([A-Za-z_][A-Za-z0-9_]*)\) ExecuteGroup\(`)

// executeGroupReceiverTypesFromSource scans every non-test, non-tag-gated
// .go file in this package's own directory and returns the receiver type
// name of every ExecuteGroup method it finds. Reads this test file's own
// directory via runtime.Caller so it resolves correctly regardless of the
// working directory `go test` runs with.
func executeGroupReceiverTypesFromSource(t *testing.T) []string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	dir := filepath.Dir(thisFile)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	var types []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		// FaultingExecutor's file only builds under the ifafaultinjection
		// build tag; skip any file gated behind it, matching
		// wrapperProbeFollowsGroupCases' documented exclusion above.
		if bytes.Contains(src, []byte("//go:build ifafaultinjection")) {
			continue
		}
		for _, match := range executeGroupReceiverPattern.FindAllSubmatch(src, -1) {
			types = append(types, string(match[1]))
		}
	}
	return types
}

// TestWrapperProbeFollowsGroupTableCoversEveryExecuteGroupReceiver is the
// #6157 review fix: TestWrapperProbeFollowsGroup's table used to be "audited
// by hand" with no gate proving the audit stayed current, so a NEW decorator
// that forwards ExecuteGroup but not ExecuteProbe would simply be absent from
// the table and both tests would stay green -- the exact bug class
// TestWrapperProbeFollowsGroup exists to catch, just reachable through the
// coverage gap in how its own table gets populated. This scans production
// source for every ExecuteGroup receiver and asserts each one has a row in
// wrapperProbeFollowsGroupCases, so an omission fails here instead of never
// being checked at all.
func TestWrapperProbeFollowsGroupTableCoversEveryExecuteGroupReceiver(t *testing.T) {
	t.Parallel()

	known := make(map[string]bool, len(wrapperProbeFollowsGroupCases))
	for _, tc := range wrapperProbeFollowsGroupCases {
		known[tc.name] = true
	}
	for _, typeName := range executeGroupReceiverTypesFromSource(t) {
		if !known[typeName] {
			t.Errorf("type %s implements ExecuteGroup in production source but has no row in wrapperProbeFollowsGroupCases -- add one (name, build, wantGroup, wantProbe, wantCount) so a decorator that forwards ExecuteGroup but not ExecuteProbe cannot ship undetected", typeName)
		}
	}
}
