// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the verify phase: the chunk comparison proves the
// active-delta reroute, the re-copy repair, and the persistent-mismatch
// failure, and every row probe asserts its wrapped cause with errors.Is.

func backfillVerifyLock() []fakeBackfillStep {
	return []fakeBackfillStep{
		backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
		backfillQueryStep("FOR UPDATE", backfillLockRows("verify", "", 0, 0, 0)),
	}
}

func backfillSnapRow(active, liveCount int64, liveHash string, shadowCount int64, shadowHash string) *fakeBackfillRows {
	return fakeBackfillRow(active, liveCount, liveHash, shadowCount, shadowHash)
}

func TestPartitionChunkSnapshotMatchUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		snap  partitionChunkSnapshot
		match bool
	}{
		{name: "equal counts and hashes match", snap: partitionChunkSnapshot{activeDeltas: 0, liveCount: 10, liveHash: "h", shadowCount: 10, shadowHash: "h"}, match: true},
		{name: "unequal counts mismatch", snap: partitionChunkSnapshot{activeDeltas: 0, liveCount: 10, liveHash: "h", shadowCount: 9, shadowHash: "h"}, match: false},
		{name: "unequal hashes mismatch", snap: partitionChunkSnapshot{activeDeltas: 0, liveCount: 10, liveHash: "live", shadowCount: 10, shadowHash: "shadow"}, match: false},
		{name: "both unequal mismatch", snap: partitionChunkSnapshot{activeDeltas: 0, liveCount: 9, liveHash: "x", shadowCount: 10, shadowHash: "y"}, match: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.snap.match(); got != tc.match {
				t.Fatalf("match() = %v, want %v for %+v", got, tc.match, tc.snap)
			}
		})
	}
}

func TestSnapshotPartitionChunkUnit(t *testing.T) {
	t.Parallel()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("chunk_deltas", errFakeBackfillIO)}}
		if _, err := snapshotPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("snapshotPartitionChunk = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("missing snapshot row fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("chunk_deltas", &fakeBackfillRows{})}}
		if _, err := snapshotPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); err == nil {
			t.Fatal("snapshotPartitionChunk with no row = nil, want an error")
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("chunk_deltas", &fakeBackfillRows{data: [][]any{{int64(0), int64(1), "h", int64(1), "h"}}, scanErr: errFakeBackfillIO}),
		}}
		if _, err := snapshotPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("snapshotPartitionChunk = %v, want an error wrapping the scan failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("chunk_deltas", &fakeBackfillRows{data: [][]any{{int64(0), int64(1), "h", int64(1), "h"}}, queryErr: errFakeBackfillIO}),
		}}
		if _, err := snapshotPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("snapshotPartitionChunk = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("snapshot decodes all five sums", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("chunk_deltas", backfillSnapRow(2, 10, "live", 10, "shadow"))}}
		snap, err := snapshotPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3")
		if err != nil {
			t.Fatalf("snapshotPartitionChunk = (%+v, %v), want no error", snap, err)
		}
		if snap != (partitionChunkSnapshot{activeDeltas: 2, liveCount: 10, liveHash: "live", shadowCount: 10, shadowHash: "shadow"}) {
			t.Fatalf("snapshotPartitionChunk = %+v, want the decoded snapshot", snap)
		}
	})
}

func TestRecopyPartitionChunkUnit(t *testing.T) {
	t.Parallel()

	t.Run("upsert error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", errFakeBackfillIO)}}
		if err := recopyPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("recopyPartitionChunk = %v, want an error wrapping the upsert failure", err)
		}
	})

	t.Run("remove error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
			backfillExecErrStep("s.fact_id <= $2", errFakeBackfillIO),
		}}
		if err := recopyPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("recopyPartitionChunk = %v, want an error wrapping the remove failure", err)
		}
	})

	t.Run("re-copy converges the chunk from live truth", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
			backfillExecStep("s.fact_id <= $2", 0),
		}}
		if err := recopyPartitionChunk(context.Background(), fake, backfillStageTarget(), "", "f3"); err != nil {
			t.Fatalf("recopyPartitionChunk = %v, want nil", err)
		}
		if len(fake.execs) != 2 {
			t.Fatalf("recopyPartitionChunk issued %d execs, want upsert plus remove", len(fake.execs))
		}
	})
}

func TestSelectPartitionVerifyIDsUnit(t *testing.T) {
	t.Parallel()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("ORDER BY fact_id ASC", errFakeBackfillIO)}}
		if _, err := selectPartitionVerifyIDs(context.Background(), fake, "", 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionVerifyIDs = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}}, scanErr: errFakeBackfillIO}),
		}}
		if _, err := selectPartitionVerifyIDs(context.Background(), fake, "", 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionVerifyIDs = %v, want an error wrapping the scan failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}}, queryErr: errFakeBackfillIO}),
		}}
		if _, err := selectPartitionVerifyIDs(context.Background(), fake, "", 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionVerifyIDs = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("ids return in keyset order", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}, {"f2"}}}),
		}}
		ids, err := selectPartitionVerifyIDs(context.Background(), fake, "", 10)
		if err != nil {
			t.Fatalf("selectPartitionVerifyIDs = (%v, %v), want no error", ids, err)
		}
		if strings.Join(ids, ",") != "f1,f2" {
			t.Fatalf("selectPartitionVerifyIDs = %v, want [f1 f2]", ids)
		}
	})
}

func TestRunVerifyUnit(t *testing.T) {
	t.Parallel()

	cursorUpdate := func() fakeBackfillStep {
		return backfillExecStep("cursor_fact_id = $2,\n    updated_at", 1)
	}

	for _, tc := range []struct {
		name         string
		steps        []fakeBackfillStep
		wantDone     bool
		wantPhase    string
		wantChunk    int
		wantMismatch int
		wantCursor   string
		wantErrIs    error
		wantText     string
	}{
		{
			name:      "begin error wraps",
			steps:     []fakeBackfillStep{backfillBeginErrStep(errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "seed error wraps",
			steps:     []fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "foreign phase returns its phase untouched",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", backfillLockRows("copy", "", 0, 0, 0)),
			},
			wantPhase: factRecordsPartitionPhaseCopy,
		},
		{
			name: "select error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryErrStep("ORDER BY fact_id ASC", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "snapshot error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryErrStep("chunk_deltas", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "active deltas reroute to delta_drain",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(5, 10, "h", 10, "h")),
				backfillExecStep("SET phase", 1),
			),
			wantPhase: factRecordsPartitionPhaseDeltaDrain,
		},
		{
			name: "reroute advance error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(5, 10, "h", 10, "h")),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "reroute commit error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(5, 10, "h", 10, "h")),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "matching chunk advances the cursor",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "h", 10, "h")),
				cursorUpdate(),
			),
			wantPhase:  factRecordsPartitionPhaseVerify,
			wantChunk:  1,
			wantCursor: "f3",
		},
		{
			name: "re-copy error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "re-check snapshot error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryErrStep("chunk_deltas", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "deltas arriving during re-copy reroute to delta_drain",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryStep("chunk_deltas", backfillSnapRow(2, 10, "h", 10, "h")),
				backfillExecStep("SET phase", 1),
			),
			wantPhase:    factRecordsPartitionPhaseDeltaDrain,
			wantMismatch: 1,
		},
		{
			name: "re-check reroute advance error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryStep("chunk_deltas", backfillSnapRow(2, 10, "h", 10, "h")),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "re-check reroute commit error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryStep("chunk_deltas", backfillSnapRow(2, 10, "h", 10, "h")),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "surviving mismatch fails closed",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "other")),
			),
			wantText: "mismatches after re-copy",
		},
		{
			name: "repaired chunk advances the cursor",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "live", 10, "shadow")),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("s.fact_id <= $2", 0),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "h", 10, "h")),
				cursorUpdate(),
			),
			wantPhase:    factRecordsPartitionPhaseVerify,
			wantChunk:    1,
			wantMismatch: 1,
			wantCursor:   "f3",
		},
		{
			name: "cursor update error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "h", 10, "h")),
				backfillExecErrStep("cursor_fact_id = $2,\n    updated_at", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "chunk commit error wraps",
			steps: append(backfillVerifyLock(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f3"}}}),
				backfillQueryStep("chunk_deltas", backfillSnapRow(0, 10, "h", 10, "h")),
				cursorUpdate(),
				backfillCommitErrStep(errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			report := &Report{}
			done, phase, err := backfillUnitRunner(fake).runVerifyUnit(context.Background(), report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("runVerifyUnit = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("runVerifyUnit done = true on error, want false")
				}
				return
			}
			if tc.wantText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("runVerifyUnit = (%v, %q, %v), want an error containing %q", done, phase, err, tc.wantText)
				}
				return
			}
			if err != nil {
				t.Fatalf("runVerifyUnit = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("runVerifyUnit = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
			if report.VerifyChunks != tc.wantChunk || report.VerifyMismatches != tc.wantMismatch || report.CursorFactID != tc.wantCursor {
				t.Fatalf("runVerifyUnit report = %+v, want %d chunks, %d mismatches at %q", report, tc.wantChunk, tc.wantMismatch, tc.wantCursor)
			}
		})
	}
}
