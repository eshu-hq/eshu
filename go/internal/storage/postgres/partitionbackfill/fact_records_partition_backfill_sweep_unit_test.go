// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the verify-sweep finish: the pending-delta and
// tail-shadow reroutes, the ready-marker stamp (including the already
// marked ON CONFLICT DO NOTHING row), and every counter probe.

func TestFinishPartitionVerifySweepUnit(t *testing.T) {
	t.Parallel()

	seed := backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1)
	lock := func() fakeBackfillStep {
		return backfillQueryStep("FOR UPDATE", backfillLockRows("verify", "f3", 9, 0, 0))
	}
	pending := func(n int64) fakeBackfillStep {
		return backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", fakeBackfillRow(n))
	}
	tail := func(n int64) fakeBackfillStep {
		return backfillQueryStep("COUNT(*) FROM", fakeBackfillRow(n))
	}

	for _, tc := range []struct {
		name       string
		steps      []fakeBackfillStep
		wantDone   bool
		wantPhase  string
		wantReady  bool
		wantMarked bool
		wantCursor string
		wantErrIs  error
	}{
		{
			name:      "seed error wraps",
			steps:     []fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "pending count error wraps",
			steps:     []fakeBackfillStep{seed, lock(), backfillQueryErrStep("COUNT(*)\nFROM fact_records_partition_delta", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "pending deltas reroute to delta_drain",
			steps: []fakeBackfillStep{
				seed, lock(), pending(3),
				backfillExecStep("SET phase", 1),
			},
			wantPhase: factRecordsPartitionPhaseDeltaDrain,
		},
		{
			name: "reroute advance error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(3),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "reroute commit error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(3),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "tail count error wraps",
			steps:     []fakeBackfillStep{seed, lock(), pending(0), backfillQueryErrStep("COUNT(*) FROM", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "tail shadow rows clean and reroute to delta_drain",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(2),
				backfillExecStep("DELETE FROM", 2),
				backfillExecStep("SET phase", 1),
			},
			wantPhase: factRecordsPartitionPhaseDeltaDrain,
		},
		{
			name: "tail delete error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(2),
				backfillExecErrStep("DELETE FROM", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "tail reroute advance error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(2),
				backfillExecStep("DELETE FROM", 2),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "tail reroute commit error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(2),
				backfillExecStep("DELETE FROM", 2),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "marker stamp error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillExecErrStep("backfill_markers", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "marker count error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillRowsAffectedErrStep("backfill_markers", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "cursor reset error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillExecStep("backfill_markers", 1),
				backfillExecErrStep("cursor_fact_id = $2,\n    updated_at", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "ready commit error wraps",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillExecStep("backfill_markers", 1),
				backfillExecStep("cursor_fact_id = $2,\n    updated_at", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "clean sweep stamps the ready marker",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillExecStep("backfill_markers", 1),
				backfillExecStep("cursor_fact_id = $2,\n    updated_at", 1),
			},
			wantDone:   true,
			wantPhase:  factRecordsPartitionPhaseReady,
			wantReady:  true,
			wantMarked: true,
		},
		{
			name: "already marked sweep stays unmarked but ready",
			steps: []fakeBackfillStep{
				seed, lock(), pending(0), tail(0),
				backfillExecStep("backfill_markers", 0),
				backfillExecStep("cursor_fact_id = $2,\n    updated_at", 1),
			},
			wantDone:  true,
			wantPhase: factRecordsPartitionPhaseReady,
			wantReady: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			report := &Report{}
			done, phase, err := backfillUnitRunner(fake).finishPartitionVerifySweep(context.Background(), fake, report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("finishPartitionVerifySweep = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("finishPartitionVerifySweep done = true on error, want false")
				}
				return
			}
			if err != nil {
				t.Fatalf("finishPartitionVerifySweep = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("finishPartitionVerifySweep = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
			if report.Ready != tc.wantReady || report.MarkedReady != tc.wantMarked || report.CursorFactID != tc.wantCursor {
				t.Fatalf("finishPartitionVerifySweep report = %+v, want ready=%v marked=%v cursor=%q", report, tc.wantReady, tc.wantMarked, tc.wantCursor)
			}
		})
	}
}

func TestCountPartitionPendingDeltasUnit(t *testing.T) {
	t.Parallel()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("COUNT(*)\nFROM fact_records_partition_delta", errFakeBackfillIO)}}
		if _, err := countPartitionPendingDeltas(context.Background(), fake); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionPendingDeltas = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("missing count row fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", &fakeBackfillRows{})}}
		if _, err := countPartitionPendingDeltas(context.Background(), fake); err == nil {
			t.Fatal("countPartitionPendingDeltas with no row = nil, want an error")
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", &fakeBackfillRows{queryErr: errFakeBackfillIO}),
		}}
		if _, err := countPartitionPendingDeltas(context.Background(), fake); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionPendingDeltas = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", &fakeBackfillRows{data: [][]any{{"many"}}}),
		}}
		if _, err := countPartitionPendingDeltas(context.Background(), fake); err == nil {
			t.Fatal("countPartitionPendingDeltas with an unscannable row = nil, want an error")
		}
	})

	t.Run("post-scan iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", &fakeBackfillRows{data: [][]any{{int64(2)}}, queryErr: errFakeBackfillIO}),
		}}
		if _, err := countPartitionPendingDeltas(context.Background(), fake); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionPendingDeltas = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("count reports pending deltas", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*)\nFROM fact_records_partition_delta", fakeBackfillRow(int64(4))),
		}}
		got, err := countPartitionPendingDeltas(context.Background(), fake)
		if err != nil {
			t.Fatalf("countPartitionPendingDeltas = (%d, %v), want no error", got, err)
		}
		if got != 4 {
			t.Fatalf("countPartitionPendingDeltas = %d, want 4", got)
		}
	})
}

func TestCountPartitionTailShadowRowsUnit(t *testing.T) {
	t.Parallel()
	target := backfillStageTarget()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("COUNT(*) FROM", errFakeBackfillIO)}}
		if _, err := countPartitionTailShadowRows(context.Background(), fake, target, ""); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionTailShadowRows = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("missing count row fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("COUNT(*) FROM", &fakeBackfillRows{})}}
		if _, err := countPartitionTailShadowRows(context.Background(), fake, target, ""); err == nil {
			t.Fatal("countPartitionTailShadowRows with no row = nil, want an error")
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*) FROM", &fakeBackfillRows{queryErr: errFakeBackfillIO}),
		}}
		if _, err := countPartitionTailShadowRows(context.Background(), fake, target, ""); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionTailShadowRows = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*) FROM", &fakeBackfillRows{data: [][]any{{"many"}}}),
		}}
		if _, err := countPartitionTailShadowRows(context.Background(), fake, target, ""); err == nil {
			t.Fatal("countPartitionTailShadowRows with an unscannable row = nil, want an error")
		}
	})

	t.Run("post-scan iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("COUNT(*) FROM", &fakeBackfillRows{data: [][]any{{int64(1)}}, queryErr: errFakeBackfillIO}),
		}}
		if _, err := countPartitionTailShadowRows(context.Background(), fake, target, ""); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("countPartitionTailShadowRows = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("count reports tail shadow rows", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("COUNT(*) FROM", fakeBackfillRow(int64(6)))}}
		got, err := countPartitionTailShadowRows(context.Background(), fake, target, "f3")
		if err != nil {
			t.Fatalf("countPartitionTailShadowRows = (%d, %v), want no error", got, err)
		}
		if got != 6 {
			t.Fatalf("countPartitionTailShadowRows = %d, want 6", got)
		}
		if !strings.Contains(fake.queries[0], `"eshu_partition_stage"."fact_records"`) {
			t.Fatalf("countPartitionTailShadowRows queried %q, want the stage shadow parent", fake.queries[0])
		}
	})
}

func TestDeletePartitionTailShadowOrphansUnit(t *testing.T) {
	t.Parallel()
	target := backfillStageTarget()

	t.Run("delete error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("DELETE FROM", errFakeBackfillIO)}}
		if _, err := deletePartitionTailShadowOrphans(context.Background(), fake, target, "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("deletePartitionTailShadowOrphans = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("count error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillRowsAffectedErrStep("DELETE FROM", errFakeBackfillIO)}}
		if _, err := deletePartitionTailShadowOrphans(context.Background(), fake, target, "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("deletePartitionTailShadowOrphans = %v, want an error wrapping the count failure", err)
		}
	})

	t.Run("cleaned count reports deleted orphans", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecStep("DELETE FROM", 2)}}
		got, err := deletePartitionTailShadowOrphans(context.Background(), fake, target, "f3")
		if err != nil {
			t.Fatalf("deletePartitionTailShadowOrphans = (%d, %v), want no error", got, err)
		}
		if got != 2 {
			t.Fatalf("deletePartitionTailShadowOrphans = %d, want 2", got)
		}
	})
}
