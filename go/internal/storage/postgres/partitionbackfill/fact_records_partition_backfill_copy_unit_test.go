// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the copy phase: every error check in runCopyUnit
// gets a failing script (asserted with errors.Is), both sides of the
// empty-batch branch run, and the success path asserts the copied count,
// the cursor, and the phase so boolean and comparison mutants fail.

func TestRunCopyUnit(t *testing.T) {
	t.Parallel()

	seed := backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1)
	lockCopy := func() fakeBackfillStep {
		return backfillQueryStep("FOR UPDATE", backfillLockRows("copy", "", 0, 0, 0))
	}
	ids := func() *fakeBackfillRows {
		return &fakeBackfillRows{data: [][]any{{"f1"}, {"f2"}, {"f3"}}}
	}

	for _, tc := range []struct {
		name       string
		steps      []fakeBackfillStep
		wantDone   bool
		wantPhase  string
		wantRows   int64
		wantCursor string
		wantErrIs  error
		wantText   string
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
				seed,
				backfillQueryStep("FOR UPDATE", backfillLockRows("verify", "f7", 0, 0, 0)),
			},
			wantPhase: factRecordsPartitionPhaseVerify,
		},
		{
			name:      "select error wraps",
			steps:     []fakeBackfillStep{seed, lockCopy(), backfillQueryErrStep("ORDER BY fact_id ASC", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "empty batch advances to indexes",
			steps: []fakeBackfillStep{
				seed, lockCopy(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{}),
				backfillExecStep("SET phase", 1),
			},
			wantPhase: factRecordsPartitionPhaseIndexes,
		},
		{
			name: "empty batch advance error wraps",
			steps: []fakeBackfillStep{
				seed, lockCopy(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{}),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "empty batch commit error wraps",
			steps: []fakeBackfillStep{
				seed, lockCopy(),
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{}),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:      "insert error wraps",
			steps:     []fakeBackfillStep{seed, lockCopy(), backfillQueryStep("ORDER BY fact_id ASC", ids()), backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "progress update error wraps",
			steps: []fakeBackfillStep{
				seed, lockCopy(), backfillQueryStep("ORDER BY fact_id ASC", ids()),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", 3),
				backfillExecErrStep("rows_copied = rows_copied +", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "batch commit error wraps",
			steps: []fakeBackfillStep{
				seed, lockCopy(), backfillQueryStep("ORDER BY fact_id ASC", ids()),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", 3),
				backfillExecStep("rows_copied = rows_copied +", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "batch copies rows and moves the cursor",
			steps: []fakeBackfillStep{
				seed, lockCopy(), backfillQueryStep("ORDER BY fact_id ASC", ids()),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", 3),
				backfillExecStep("rows_copied = rows_copied +", 1),
			},
			wantPhase:  factRecordsPartitionPhaseCopy,
			wantRows:   3,
			wantCursor: "f3",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			report := &Report{}
			done, phase, err := backfillUnitRunner(fake).runCopyUnit(context.Background(), report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("runCopyUnit = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("runCopyUnit done = true on error, want false")
				}
				return
			}
			if err != nil {
				t.Fatalf("runCopyUnit = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("runCopyUnit = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
			if report.RowsCopied != tc.wantRows || report.CursorFactID != tc.wantCursor {
				t.Fatalf("runCopyUnit report = %+v, want %d rows at %q", report, tc.wantRows, tc.wantCursor)
			}
		})
	}
}

func TestSelectPartitionCopyIDsUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		steps     []fakeBackfillStep
		want      []string
		wantErrIs error
	}{
		{
			name:      "query error wraps",
			steps:     []fakeBackfillStep{backfillQueryErrStep("ORDER BY fact_id ASC", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "scan error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{int64(1)}}, scanErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "iteration error wraps",
			steps: []fakeBackfillStep{
				backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}}, queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:  "empty batch selects nothing",
			steps: []fakeBackfillStep{backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{})},
			want:  []string{},
		},
		{
			name:  "rows return in keyset order",
			steps: []fakeBackfillStep{backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}, {"f2"}}})},
			want:  []string{"f1", "f2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			ids, err := selectPartitionCopyIDs(context.Background(), fake, "", 10)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("selectPartitionCopyIDs = (%v, %v), want an error wrapping the failure", ids, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("selectPartitionCopyIDs = (%v, %v), want no error", ids, err)
			}
			if strings.Join(ids, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("selectPartitionCopyIDs = %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestInsertPartitionCopyBatchUnit(t *testing.T) {
	t.Parallel()

	t.Run("exec error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", errFakeBackfillIO)}}
		if _, err := insertPartitionCopyBatch(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("insertPartitionCopyBatch = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("rows-affected error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillRowsAffectedErrStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", errFakeBackfillIO)}}
		if _, err := insertPartitionCopyBatch(context.Background(), fake, backfillStageTarget(), "", "f3"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("insertPartitionCopyBatch = %v, want an error wrapping the count failure", err)
		}
	})

	t.Run("copied count reports inserted rows", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", 7)}}
		got, err := insertPartitionCopyBatch(context.Background(), fake, backfillStageTarget(), "", "f3")
		if err != nil {
			t.Fatalf("insertPartitionCopyBatch = (%d, %v), want no error", got, err)
		}
		if got != 7 {
			t.Fatalf("insertPartitionCopyBatch = %d, want 7", got)
		}
	})
}
