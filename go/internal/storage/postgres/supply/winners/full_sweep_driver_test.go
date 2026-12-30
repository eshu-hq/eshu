// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// TestPlanWinnersFullSweepStep pins the sweep routing under the lock, after
// the guard let the full run: a running sweep of this contract continues;
// a newer target stands down; an older target, a flipped gate or a moved
// watermark restarts; a closed gate writes nothing (round-3 ruling decision
// 1: no single-transaction full); with no sweep running the guard decides.
func TestPlanWinnersFullSweepStep(t *testing.T) {
	binary := SupplyChainImpactWinnersContractVersion
	prev := time.Unix(1000, 0).UTC()
	running := winnersFullSweep{Running: true, TargetContract: binary, SupportsReady: true, PrevWatermark: prev}
	current := supplychaincore.SupplyChainImpactWinnersContract{Present: true, HasVersion: true, StoredVersion: binary, BinaryVersion: binary}
	stale := supplychaincore.SupplyChainImpactWinnersContract{Present: true, HasVersion: true, StoredVersion: binary - 1, BinaryVersion: binary}
	newer := supplychaincore.SupplyChainImpactWinnersContract{Present: true, HasVersion: true, StoredVersion: binary + 1, BinaryVersion: binary}
	with := func(f func(*winnersFullSweep)) winnersFullSweep { s := running; f(&s); return s }
	cases := []struct {
		name      string
		sweep     winnersFullSweep
		stored    supplychaincore.SupplyChainImpactWinnersContract
		watermark time.Time
		want      winnersFullSweepPlan
	}{
		{"running continues on a stale contract", running, stale, prev, winnersFullSweepPlanBatch},
		{"ranges done runs the final step", with(func(s *winnersFullSweep) { s.RangesDone = true }), stale, prev, winnersFullSweepPlanFinal},
		{"newer target stands down", with(func(s *winnersFullSweep) { s.TargetContract = binary + 1 }), stale, prev, winnersFullSweepPlanStandDown},
		{"older target restarts", with(func(s *winnersFullSweep) { s.TargetContract = binary - 1 }), stale, prev, winnersFullSweepPlanStart},
		{"sweep pinned not-ready by an older binary restarts", with(func(s *winnersFullSweep) { s.SupportsReady = false }), stale, prev, winnersFullSweepPlanStart},
		{"moved watermark restarts", running, stale, prev.Add(time.Second), winnersFullSweepPlanStart},
		{"watermark created mid-sweep restarts", with(func(s *winnersFullSweep) { s.PrevWatermark = time.Time{} }), stale, prev, winnersFullSweepPlanStart},
		{"idle and current stops", winnersFullSweep{}, current, prev, winnersFullSweepPlanStop},
		{"idle and newer stands down", winnersFullSweep{}, newer, prev, winnersFullSweepPlanStandDown},
		{"idle and stale starts", winnersFullSweep{}, stale, prev, winnersFullSweepPlanStart},
		{"idle with no watermark starts", winnersFullSweep{}, supplychaincore.SupplyChainImpactWinnersContract{BinaryVersion: binary}, time.Time{}, winnersFullSweepPlanStart},
	}
	for _, tc := range cases {
		if got := planWinnersFullSweepStep(tc.sweep, tc.stored, winnersFullUnlessCurrent, tc.watermark); got != tc.want {
			t.Errorf("%s: plan = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// fullSweepRow is a one-row result that assigns its values to the scan
// destinations in order, so a test sees exactly which column lands where.
type fullSweepRow struct {
	values []any
	done   bool
}

func (r *fullSweepRow) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}
func (r *fullSweepRow) Err() error   { return nil }
func (r *fullSweepRow) Close() error { return nil }
func (r *fullSweepRow) Scan(dest ...any) error {
	for i, d := range dest {
		if err := convertAssignForTest(d, r.values[i]); err != nil {
			return err
		}
	}
	return nil
}

// TestScanWinnersFullSweepColumnOrder pins scanWinnersFullSweep to
// winnersFullSweepColumns: every column carries a distinct value, so two
// swapped destinations fail (#11119 review P1-3).
func TestScanWinnersFullSweepColumnOrder(t *testing.T) {
	cols := strings.Split(strings.Join(strings.Fields(winnersFullSweepColumns), " "), ", ")
	if len(cols) != 22 {
		t.Fatalf("winnersFullSweepColumns has %d columns, want 22: %v", len(cols), cols)
	}
	s0, s1, s2 := time.Unix(10, 0).UTC(), time.Unix(20, 0).UTC(), time.Unix(30, 0).UTC()
	row := &fullSweepRow{values: []any{
		int64(9), int64(8), s0, s1, true,
		"pkg", "repo", "digest", "c0", "adv", true,
		int64(1), int64(2), int64(3), int64(4), int64(5), int64(6), int64(7), int64(11),
		s2, "keyed_cap", `{"activation": 12, "fact_upsert": 13}`,
	}}
	got, err := scanWinnersFullSweep(row)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := winnersFullSweep{
		FullID: 9, TargetContract: 8, Running: true, SStart: s0, PrevWatermark: s1, SupportsReady: true,
		Cursor:     &winnersFullSweepIdent{"pkg", "repo", "digest", "c0", "adv"},
		RangesDone: true, BatchesDone: 1,
		Counts:    winnersFullSweepCounts{Copies: 2, Identifiers: 3, Drained: 4, Inserted: 5, Updated: 6, Deleted: 7, Unchanged: 11},
		StartedAt: s2, Reason: "keyed_cap",
	}
	if got.Cursor == nil || *got.Cursor != *want.Cursor {
		t.Fatalf("cursor = %+v, want %+v", got.Cursor, want.Cursor)
	}
	if !maps.Equal(got.DrainedBySource, winnersCaptureTally{"activation": 12, "fact_upsert": 13}) {
		t.Fatalf("drained tally = %v", got.DrainedBySource)
	}
	got.Cursor, want.Cursor, got.DrainedBySource = nil, nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scan = %+v\nwant %+v", got, want)
	}
}

// TestWinnersFullSweepStartResetsAndFinishNeedsRangesDone pins the sweep-row
// state machine: the start resets the cursor and ranges_done (a restarted
// sweep never resumes the old cursor), the advance refuses a sweep whose
// ranges are done and binds the last-range flag, and the finish matches only
// a sweep whose ranges are done (review P2-1).
func TestWinnersFullSweepStartResetsAndFinishNeedsRangesDone(t *testing.T) {
	for _, want := range []string{
		"cursor_package_id = NULL, cursor_repository_id = NULL, cursor_subject_digest = NULL",
		"cursor_c0 = NULL, cursor_advisory_id = NULL, ranges_done = FALSE",
		"batches_done = 0, copies_scanned = 0",
	} {
		if !strings.Contains(startWinnersFullSweepSQL, want) {
			t.Fatalf("start does not reset %q", want)
		}
	}
	if !strings.Contains(advanceWinnersFullSweepSQL, "ranges_done = $19::boolean") ||
		!strings.HasSuffix(strings.TrimSpace(strings.Split(advanceWinnersFullSweepSQL, "RETURNING")[0]), "AND NOT ranges_done") {
		t.Fatalf("advance must bind the last-range flag and refuse a sweep whose ranges are done")
	}
	if !strings.HasSuffix(strings.TrimSpace(strings.Split(finishWinnersFullSweepSQL, "RETURNING")[0]), "AND ranges_done") {
		t.Fatalf("finish must match only a sweep whose ranges are done")
	}
}

// TestWinnersFullSweepRangeCursor pins the new cursor: nil on the last range
// (ranges_done carries the state), nil on any NULL part of a closed range
// (the batch then fails closed), the five parts otherwise.
func TestWinnersFullSweepRangeCursor(t *testing.T) {
	p := func(s string) *string { return &s }
	full := [5]*string{p("a"), p("b"), p("c"), p(""), p("e")}
	if got := winnersFullSweepRangeCursor(true, full); got != nil {
		t.Fatalf("last range cursor = %+v, want nil", got)
	}
	if got := winnersFullSweepRangeCursor(false, [5]*string{p("a"), nil, p("c"), p("d"), p("e")}); got != nil {
		t.Fatalf("closed range with a NULL part = %+v, want nil", got)
	}
	got := winnersFullSweepRangeCursor(false, full)
	if got == nil || *got != (winnersFullSweepIdent{"a", "b", "c", "", "e"}) {
		t.Fatalf("closed range cursor = %+v", got)
	}
}

// winnersDirtyLogWriterRE matches a statement that writes the dirty log.
var winnersDirtyLogWriterRE = regexp.MustCompile(`(?i)(INSERT INTO|UPDATE|DELETE FROM)\s+supply_chain_impact_winners_dirty_log\b`)

// winnersDirtyLogWriterFiles lists the non-test Go files of sources that
// write the dirty log.
func winnersDirtyLogWriterFiles(sources map[string]string) []string {
	var out []string
	for name, body := range sources {
		if winnersDirtyLogWriterRE.MatchString(body) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// winnersDirtyLogLockedWriters are the files whose dirty-log writes all run
// under the resweep lock discipline in the same transaction:
//   - exclusive resweep lock (claimSupplyChainImpactWinnersResweep): full sweep
//     range drain, final scope-mark drain, K=1 staging collapse, and K=1 settle
//     drains/convert;
//   - shared resweep lock + exclusive per-shard lock
//     (claimSupplyChainImpactWinnersShard / claimSupplyChainImpactWinnersScopeFanout):
//     K=16 sharded collapse, scope fan-out, and per-shard settle drain
//     (sharding.go), which are mutually exclusive
//     with any exclusive full sweep and strictly disjoint across shards (#11940).
//
// The capture functions write staging only since migration 310 (latest
// definitions 310, 355, 383, and 384).
var winnersDirtyLogLockedWriters = []string{
	"supply/winners/full_sweep_marks.go",
	"supply/winners/full_sweep_range.go",
	"supply/winners/keyed_settle_sql.go",
	"supply/winners/sharding.go",
	"supply/winners/staging_collapse.go",
}

// TestWinnersDirtyLogWritersHoldTheResweepLock guards the one-snapshot
// argument of the sweep range drain: a new dirty-log writer outside the
// resweep lock could update a mark the drain then deletes. A new writer must
// be added here only after it is proven to run under the lock. The seeded
// half shows the scan catches a planted writer.
func TestWinnersDirtyLogWritersHoldTheResweepLock(t *testing.T) {
	postgresRoot := filepath.Join("..", "..")
	sources := map[string]string{}
	err := filepath.WalkDir(postgresRoot, func(path string, e os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if e.IsDir() {
			if e.Name() == "migrations" {
				return filepath.SkipDir
			}
			return nil
		}
		name := e.Name()
		if filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(postgresRoot, path)
		if relErr != nil {
			return relErr
		}
		sources[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := winnersDirtyLogWriterFiles(sources); strings.Join(got, ",") != strings.Join(winnersDirtyLogLockedWriters, ",") {
		t.Fatalf("dirty-log writers = %v, want %v (prove a new writer holds the resweep lock first)", got, winnersDirtyLogLockedWriters)
	}
	sources["seeded_writer.go"] = "const x = `UPDATE supply_chain_impact_winners_dirty_log SET dirty_version = 0`"
	if got := winnersDirtyLogWriterFiles(sources); len(got) != len(winnersDirtyLogLockedWriters)+1 {
		t.Fatalf("seeded writer not caught: %v", got)
	}
}

// convertAssignForTest assigns one scanned value the way database/sql does
// for the destination types scanWinnersFullSweep uses.
func convertAssignForTest(dest, value any) error {
	if s, ok := dest.(sql.Scanner); ok {
		return s.Scan(value)
	}
	switch d := dest.(type) {
	case *int64:
		*d = value.(int64)
	case *bool:
		*d = value.(bool)
	case *time.Time:
		*d = value.(time.Time)
	case *string:
		*d = value.(string)
	case **string:
		if value == nil {
			*d = nil
		} else {
			*d = value.(*string)
		}
	default:
		return fmt.Errorf("unsupported scan destination %T", dest)
	}
	return nil
}
