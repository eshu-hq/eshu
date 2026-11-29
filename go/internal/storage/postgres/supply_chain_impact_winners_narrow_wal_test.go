// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"testing"
	"time"
)

// narrowMarginalRuns is how many fresh-scope write windows each arm of the
// index-expression marginal measures. The bar takes the per-arm minimum, so
// one window that absorbed foreign WAL (autovacuum, the checkpointer, a hint
// bit flush) cannot decide the verdict; a real regression raises every window.
const narrowMarginalRuns = 3

// narrowCurrentLSNSQL reads the WAL insert location, not the write location.
//
// PostgreSQL documents pg_current_wal_lsn as the write location, "the end of
// what has actually been written out from the server's internal buffers",
// while pg_current_wal_insert_lsn is the insertion location, "the 'logical'
// end of the write-ahead log at any instant"
// (https://www.postgresql.org/docs/18/functions-admin.html, "Notes" under
// Table 9.97). The CI database runs with synchronous_commit = off (see
// .github/workflows/reducer-contention-gate.yml), so no commit forces
// XLogWrite and the write location advances only when the WAL writer or a
// full buffer pushes it. A window's delta then lands on a chunk boundary: the
// #11696 gate failure read deltas of exactly 1310720 and 4194304 bytes (1.25
// and 4 MiB) for two windows that inserted comparable WAL. The insert
// location moves with every record, so it is the exact generated-byte count.
// It also needs no superuser grant.
const narrowCurrentLSNSQL = `SELECT pg_current_wal_insert_lsn()`

// narrowWindow is one measured fact-write window.
type narrowWindow struct {
	walBytes int64
	wall     time.Duration
}

// narrowCurrentLSN returns the current WAL insert location.
func narrowCurrentLSN(t *testing.T, h *keyedHarness) string {
	t.Helper()
	var lsn string
	if err := h.db.QueryRowContext(h.ctx, narrowCurrentLSNSQL).Scan(&lsn); err != nil {
		t.Fatalf("current lsn: %v", err)
	}
	return lsn
}

// narrowWALBytes returns the WAL byte delta between two insert-location
// readings.
func narrowWALBytes(t *testing.T, h *keyedHarness, before, after string) int64 {
	t.Helper()
	var n int64
	if err := h.db.QueryRowContext(h.ctx, `SELECT pg_wal_lsn_diff($1, $2)`, after, before).Scan(&n); err != nil {
		t.Fatalf("wal diff: %v", err)
	}
	return n
}

// narrowMeasureWindow writes one fresh scope of n findings and reports the WAL
// and wall time that window cost.
func narrowMeasureWindow(t *testing.T, h *keyedHarness, scope string, n int, pkgBase string) narrowWindow {
	t.Helper()
	before := narrowCurrentLSN(t, h)
	start := time.Now()
	narrowWriteScope(t, h, scope, n, pkgBase)
	wall := time.Since(start)
	return narrowWindow{walBytes: narrowWALBytes(t, h, before, narrowCurrentLSN(t, h)), wall: wall}
}

// narrowMeasureArm runs narrowMarginalRuns windows on fresh scopes named
// after arm, so the arm's windows share the index state the caller set up.
func narrowMeasureArm(t *testing.T, h *keyedHarness, arm string, facts int) []narrowWindow {
	t.Helper()
	windows := make([]narrowWindow, 0, narrowMarginalRuns)
	for r := 0; r < narrowMarginalRuns; r++ {
		tag := fmt.Sprintf("%sr%d", arm, r)
		windows = append(windows, narrowMeasureWindow(t, h, "vuln-intel://11142-narrow-"+tag+"/s0000", facts, tag))
	}
	return windows
}

// narrowMinWindow returns the lowest-WAL and lowest-wall values across
// windows. Foreign work only adds to a window, so the minimum is the least
// contaminated estimate of what the writes themselves cost. It panics on an
// empty slice: a bar with no measurement must not read as a pass.
func narrowMinWindow(windows []narrowWindow) narrowWindow {
	if len(windows) == 0 {
		panic("narrowMinWindow: no windows measured")
	}
	best := windows[0]
	for _, w := range windows[1:] {
		if w.walBytes < best.walBytes {
			best.walBytes = w.walBytes
		}
		if w.wall < best.wall {
			best.wall = w.wall
		}
	}
	return best
}

// narrowMarginalPerFact returns the index maintenance cost per fact: the
// without-index arm's minimum subtracted from the with-index arm's minimum.
func narrowMarginalPerFact(without, with []narrowWindow, facts int) (walPerFact, cpuMsPerFact float64) {
	w0, w1 := narrowMinWindow(without), narrowMinWindow(with)
	walPerFact = float64(w1.walBytes-w0.walBytes) / float64(facts)
	cpuMsPerFact = float64((w1.wall - w0.wall).Nanoseconds()) / float64(facts) / 1e6
	return walPerFact, cpuMsPerFact
}

// narrowMarginalBarPasses reports whether index maintenance costs less WAL per
// fact than a second heap write of the prototype shape.
func narrowMarginalBarPasses(marginalWALPerFact, prototypeWALPerFact float64) bool {
	return marginalWALPerFact < prototypeWALPerFact
}

// TestNarrowMarginalBarSeededRedGreen is the seeded RED/GREEN pair for the
// index-expression marginal bar. The GREEN rows replay the #11696 failure
// shape (one foreign-WAL window in the with-index arm) and must pass; the RED
// rows plant a real regression (every with-index window costs a second heap
// write) and must trip, so taking the minimum cannot hide a true violation.
func TestNarrowMarginalBarSeededRedGreen(t *testing.T) {
	t.Parallel()
	const (
		facts     = 500
		prototype = 5067.0
		base      = 1310720 // 1.25 MiB, the without-index window from the failing log
	)
	win := func(bytes ...int64) []narrowWindow {
		out := make([]narrowWindow, 0, len(bytes))
		for _, b := range bytes {
			out = append(out, narrowWindow{walBytes: b, wall: time.Second})
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		without, with []narrowWindow
		wantPass      bool
	}{
		{"clean arms pass", win(base, base, base), win(base+90000, base+95000, base+100000), true},
		{"one foreign-WAL with-index window passes (the 4 MiB window of run 46235090707)", win(base, base, base), win(4194304, base+90000, base+100000), true},
		{"one foreign-WAL without-index window passes", win(base, 4194304, base), win(base+90000, base+95000, base+100000), true},
		{"every with-index window over a second heap write trips", win(base, base, base), win(7000000, 7100000, 7200000), false},
		{"marginal exactly at the prototype trips", win(base), win(base + int64(prototype)*facts), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			marginal, _ := narrowMarginalPerFact(tc.without, tc.with, facts)
			if got := narrowMarginalBarPasses(marginal, prototype); got != tc.wantPass {
				t.Errorf("marginal %.0f bytes/fact vs prototype %.0f: pass = %v, want %v", marginal, prototype, got, tc.wantPass)
			}
		})
	}
	t.Run("empty arm panics rather than passing", func(t *testing.T) {
		t.Parallel()
		defer func() {
			if recover() == nil {
				t.Error("narrowMarginalPerFact on an empty arm did not panic: an unmeasured bar must not read as a pass")
			}
		}()
		narrowMarginalPerFact(nil, win(base), facts)
	})
}

// narrowWindowBytes lists each window's WAL bytes for the proof log.
func narrowWindowBytes(windows []narrowWindow) []int64 {
	out := make([]int64, 0, len(windows))
	for _, w := range windows {
		out = append(out, w.walBytes)
	}
	return out
}
