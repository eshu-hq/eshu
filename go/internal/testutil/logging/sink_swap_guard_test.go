// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logging

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// allowedSinkSwaps lists the test functions, keyed "path#Func" relative to
// the go/ directory, that may swap a global sink without this package. Each
// entry needs a reason a capture through CaptureStandardLogger or
// CaptureSlogDefault cannot serve.
var allowedSinkSwaps = map[string]string{
	// coreserve is its own Go module and pins a published go/ release that
	// predates this package, so it cannot import it yet. The test is
	// sequential and restores slog.Default itself. Migrate it to
	// CaptureSlogDefault when coreserve's go.mod moves to a release that
	// carries internal/testutil/logging, then drop this entry.
	"coreserve/postgres_test.go#TestBoundedConnectorNilLoggerUsesDefault": "nested module cannot import testutil/logging until its go/ pin advances",
	// coreserve_test is an external test package pinned by
	// TestTestsImportNoInternalPackages and cannot import any internal/
	// package (including internal/testutil/logging). The test is sequential
	// and restores slog.Default via t.Cleanup.
	"coreserve/ask_test.go#TestBuildAskNilLoggerFallsBackToSlogDefault": "external coreserve_test package cannot import internal/testutil/logging",
	// Benchmarks: the captures take *testing.T, and these only silence the
	// sink with io.Discard. go test runs benchmarks after every test has
	// finished, so no capture can observe the swap, and io.Discard is safe
	// for concurrent writes.
	"internal/reducer/rationale_edge_materialization_bench_test.go#BenchmarkRationaleEdgeMaterializationHandlerRepoScale": "benchmark discards logs",
	"internal/reducer/workload_deployment_sources_bench_test.go#BenchmarkLogDeploymentSourceGuardStatsDebugDisabled":      "benchmark discards logs",
	"internal/reducer/workload_deployment_sources_bench_test.go#BenchmarkLogDeploymentSourceGuardStatsWrongTypeDominated": "benchmark discards logs",
	"internal/reducer/workload_deployment_sources_bench_test.go#BenchmarkLogDeploymentSourceGuardStatsDebugEnabled":       "benchmark discards logs",
	"internal/storage/postgres/backfill/block_telemetry_bench_test.go#discardLog":                                         "benchmark helper (*testing.B) discards logs",
}

// TestNoRawGlobalLogSinkSwapsInTests fails when a _test.go file under go/
// references log.SetOutput, log.SetFlags, log.SetPrefix, slog.SetDefault, or
// a setter on log.Default() outside this package (see findGlobalSinkSwaps for
// every spelling), unless the enclosing function is in allowedSinkSwaps. Use
// CaptureStandardLogger or CaptureSlogDefault, or inject a logger into the
// code under test.
func TestNoRawGlobalLogSinkSwapsInTests(t *testing.T) {
	t.Parallel()

	goRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve go/ root: %v", err)
	}
	self, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("resolve package dir: %v", err)
	}

	var violations []string
	used := map[string]bool{}
	err = filepath.WalkDir(goRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == self || d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(goRoot, path)
		if err != nil {
			return err
		}
		found, err := findGlobalSinkSwaps(path)
		if err != nil {
			return err
		}
		for _, f := range found {
			key := filepath.ToSlash(rel) + "#" + f.function
			if _, ok := allowedSinkSwaps[key]; ok {
				used[key] = true
				continue
			}
			violations = append(violations, filepath.ToSlash(rel)+":"+strconv.Itoa(f.line)+": "+f.function+": "+f.call)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", goRoot, err)
	}

	sort.Strings(violations)
	if len(violations) > 0 {
		t.Errorf("%d raw global log sink swap(s) in tests; use logging.CaptureStandardLogger or logging.CaptureSlogDefault, or inject a logger:\n%s",
			len(violations), strings.Join(violations, "\n"))
	}
	for key := range allowedSinkSwaps {
		if !used[key] {
			t.Errorf("allowedSinkSwaps entry %q matches no swap; remove it", key)
		}
	}
}

// sinkSwapCase is one in-memory source snippet and the swaps the detector must
// report for it, as "function:call" in source order.
type sinkSwapCase struct {
	name string
	src  string
	want []string
}

// TestFindGlobalSinkSwapsSpellings pins the detector against every spelling
// that repoints a process-global logger, and against lookalikes that must stay
// clean, so the repo walk cannot pass by missing a spelling (#11774).
func TestFindGlobalSinkSwapsSpellings(t *testing.T) {
	t.Parallel()

	cases := []sinkSwapCase{
		{
			name: "aliased import, package-level call and helper",
			src: `package p

import (
	stdlog "log"
	"log/slog"
	"io"
	"testing"
)

// slog.SetDefault in a comment is not a call.
func TestA(t *testing.T) {
	stdlog.SetOutput(io.Discard)
	stdlog.SetFlags(0)
	slog.SetDefault(slog.Default())
	stdlog.Printf("ok")
}

func helper() { slog.SetDefault(nil) }
`,
			want: []string{"TestA:log.SetOutput", "TestA:log.SetFlags", "TestA:log/slog.SetDefault", "helper:log/slog.SetDefault"},
		},
		{
			name: "log.SetPrefix",
			src: `package p

import "log"

func TestA() { log.SetPrefix("x") }
`,
			want: []string{"TestA:log.SetPrefix"},
		},
		{
			name: "dot-imported log",
			src: `package p

import (
	"io"
	. "log"
)

func TestA() {
	SetOutput(io.Discard)
	SetFlags(0)
	SetPrefix("x")
	Printf("ok")
}
`,
			want: []string{"TestA:log.SetOutput", "TestA:log.SetFlags", "TestA:log.SetPrefix"},
		},
		{
			name: "dot-imported slog",
			src: `package p

import . "log/slog"

func TestA() {
	SetDefault(Default())
	SetLogLoggerLevel(LevelDebug)
}
`,
			want: []string{"TestA:log/slog.SetDefault"},
		},
		{
			name: "dot-imported log with a local SetOutput method stays clean",
			src: `package p

import (
	"io"
	. "log"
)

type sink struct{}

func (sink) SetOutput(io.Writer) {}

func TestA() {
	var s sink
	s.SetOutput(io.Discard)
	Printf("ok")
}
`,
		},
		{
			name: "function values, arguments and field assignments",
			src: `package p

import (
	"log"
	"log/slog"
)

var pkgLevel = slog.SetDefault

type hooks struct{ set func(w any) }

func TestA() {
	f := log.SetOutput
	var g = log.SetFlags
	register(log.SetPrefix)
	var h hooks
	h.set = log.SetOutput
	_ = hooks{set: log.SetOutput}
	_, _, _ = f, g, h
}
`,
			want: []string{
				"<package>:log/slog.SetDefault",
				"TestA:log.SetOutput", "TestA:log.SetFlags", "TestA:log.SetPrefix",
				"TestA:log.SetOutput", "TestA:log.SetOutput",
			},
		},
		{
			name: "dot-imported function value",
			src: `package p

import . "log"

func TestA() {
	f := SetOutput
	register(SetFlags)
	_ = f
}
`,
			want: []string{"TestA:log.SetOutput", "TestA:log.SetFlags"},
		},
		{
			name: "setters chained off the default logger",
			src: `package p

import (
	"io"
	stdlog "log"
	"log/slog"
)

func TestA() {
	stdlog.Default().SetOutput(io.Discard)
	stdlog.Default().SetFlags(0)
	stdlog.Default().SetPrefix("x")
	slog.Default().SetOutput(io.Discard)
	f := stdlog.Default().SetOutput
	_ = f
}
`,
			want: []string{
				"TestA:log.Default().SetOutput", "TestA:log.Default().SetFlags", "TestA:log.Default().SetPrefix",
				"TestA:log/slog.Default().SetOutput", "TestA:log.Default().SetOutput",
			},
		},
		{
			name: "dot-imported default logger chain",
			src: `package p

import . "log"

func TestA() { Default().SetPrefix("x") }
`,
			want: []string{"TestA:log.Default().SetPrefix"},
		},
		{
			name: "a deferred call counts once",
			src: `package p

import "log"

func TestA() { defer log.SetOutput(nil) }
`,
			want: []string{"TestA:log.SetOutput"},
		},
		{
			name: "reads and lookalikes stay clean",
			src: `package p

import (
	"io"
	"log"
	"log/slog"
)

// log.SetOutput(io.Discard) and slog.SetDefault(nil) in a comment are not calls.
type sink struct{}

func (sink) SetOutput(io.Writer) {}
func (sink) SetFlags(int)        {}

func TestA() {
	logger := slog.Default()
	std := log.Default()
	slog.SetLogLoggerLevel(slog.LevelDebug)
	log.Printf("ok")
	std.Println("read only")
	var s sink
	s.SetOutput(io.Discard)
	s.SetFlags(0)
	_ = logger
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "p_test.go")
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			found, err := findGlobalSinkSwaps(path)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range found {
				got = append(got, f.function+":"+f.call)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("findGlobalSinkSwaps = %v, want %v", got, tc.want)
			}
		})
	}
}
