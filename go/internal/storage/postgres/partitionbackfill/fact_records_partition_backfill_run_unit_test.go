// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for RunPass, the progress-row probe, and the phase
// dispatcher. Success paths assert every returned field (phase, done,
// report counters) so boolean and comparison mutants change the verdict,
// and every failure path asserts errors.Is against the scripted sentinel.

func backfillStageTarget() partitionShadowTarget {
	return partitionShadowTarget{liveSchema: "public", shadowSchema: "eshu_partition_stage", parent: "fact_records", leafPrefix: "fact_records_"}
}

func backfillCopySuccessSteps() []fakeBackfillStep {
	// The runUnit flow probes progress twice: loadProgress routes the unit,
	// then the unit re-locks the row inside its own transaction. Each lock
	// step mints fresh rows: a consumed cursor cannot be re-read.
	seed := func() fakeBackfillStep {
		return backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1)
	}
	lock := func() fakeBackfillStep {
		return backfillQueryStep("FOR UPDATE", backfillLockRows("copy", "", 0, 0, 0))
	}
	return []fakeBackfillStep{
		seed(), lock(),
		seed(), lock(),
		backfillQueryStep("ORDER BY fact_id ASC", &fakeBackfillRows{data: [][]any{{"f1"}, {"f2"}, {"f3"}}}),
		backfillExecStep("ON CONFLICT (domain_family, fact_id) DO NOTHING", 3),
		backfillExecStep("rows_copied = rows_copied +", 1),
	}
}

func backfillResolvePublicSteps() []fakeBackfillStep {
	return resolveSuccessSteps("public", "r", "p")
}

func TestRunPassUnit(t *testing.T) {
	t.Parallel()

	t.Run("nil database fails closed", func(t *testing.T) {
		t.Parallel()
		report, err := RunPass(context.Background(), nil, Config{})
		if err == nil || !strings.Contains(err.Error(), "requires a database") {
			t.Fatalf("RunPass(nil) = (%+v, %v), want a database error", report, err)
		}
	})

	t.Run("readiness probe error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryErrStep("fact_records_partition_backfill_markers", errFakeBackfillIO),
		}}
		if _, err := RunPass(context.Background(), fake, Config{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("RunPass = %v, want an error wrapping the probe failure", err)
		}
	})

	t.Run("stamped marker takes the already-ready fast path", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(true)),
		}}
		report, err := RunPass(context.Background(), fake, Config{})
		if err != nil {
			t.Fatalf("RunPass = (%+v, %v), want no error", report, err)
		}
		if !report.Ready || !report.AlreadyReady || report.Phase != factRecordsPartitionPhaseReady || report.MarkedReady {
			t.Fatalf("RunPass = %+v, want the already-ready report", report)
		}
		if len(fake.queries) != 1 {
			t.Fatalf("RunPass issued %d queries, want exactly the marker probe", len(fake.queries))
		}
	})

	t.Run("database without Beginner fails closed", func(t *testing.T) {
		t.Parallel()
		inner := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false)),
		}}
		_, err := RunPass(context.Background(), &queryOnlyBackfillDB{inner}, Config{})
		if err == nil || !strings.Contains(err.Error(), "transaction beginner") {
			t.Fatalf("RunPass = %v, want a transaction-beginner error", err)
		}
	})

	t.Run("target resolution error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false)),
			backfillQueryErrStep("current_schema", errFakeBackfillIO),
		}}
		if _, err := RunPass(context.Background(), fake, Config{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("RunPass = %v, want an error wrapping the target failure", err)
		}
	})

	t.Run("cancelled context aborts the pass", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: append(
			[]fakeBackfillStep{backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false))},
			backfillResolvePublicSteps()...,
		)}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		report, err := RunPass(ctx, fake, Config{MaxBatches: 1})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunPass = (%+v, %v), want context.Canceled", report, err)
		}
		if report.Phase != "" {
			t.Fatalf("RunPass phase = %q, want no phase after cancellation", report.Phase)
		}
	})

	t.Run("progress error aborts the pass", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: append(
			append(
				[]fakeBackfillStep{backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false))},
				backfillResolvePublicSteps()...,
			),
			backfillBeginErrStep(errFakeBackfillIO),
		)}
		if _, err := RunPass(context.Background(), fake, Config{MaxBatches: 1}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("RunPass = %v, want an error wrapping the progress failure", err)
		}
	})

	t.Run("one copy unit fills the report", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: append(
			append(
				[]fakeBackfillStep{backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false))},
				backfillResolvePublicSteps()...,
			),
			backfillCopySuccessSteps()...,
		)}
		report, err := RunPass(context.Background(), fake, Config{MaxBatches: 1})
		if err != nil {
			t.Fatalf("RunPass = (%+v, %v), want no error", report, err)
		}
		if report.Phase != factRecordsPartitionPhaseCopy || report.RowsCopied != 3 || report.CursorFactID != "f3" {
			t.Fatalf("RunPass = %+v, want the copy-unit report", report)
		}
	})

	t.Run("unit error propagates the phase", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: append(
			append(
				[]fakeBackfillStep{backfillQueryStep("fact_records_partition_backfill_markers", fakeBackfillRow(false))},
				backfillResolvePublicSteps()...,
			),
			backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
			backfillQueryStep("FOR UPDATE", backfillLockRows("bogus", "", 0, 0, 0)),
		)}
		report, err := RunPass(context.Background(), fake, Config{MaxBatches: 1})
		if err == nil || !strings.Contains(err.Error(), `unexpected phase "bogus"`) {
			t.Fatalf("RunPass = (%+v, %v), want the unexpected-phase error", report, err)
		}
		if report.Phase != "" {
			t.Fatalf("RunPass phase = %q, want no phase on unit error", report.Phase)
		}
	})
}

func TestLoadProgressUnit(t *testing.T) {
	t.Parallel()

	newRunner := func(steps []fakeBackfillStep) (*partitionBackfillRunner, *fakeBackfillDB) {
		fake := &fakeBackfillDB{steps: steps}
		return &partitionBackfillRunner{beginner: fake, database: fake, target: backfillStageTarget(), config: Config{}.withDefaults()}, fake
	}
	lockCopy := func() *fakeBackfillRows { return backfillLockRows("copy", "f9", 11, 5, 2) }

	t.Run("begin error wraps", func(t *testing.T) {
		t.Parallel()
		runner, _ := newRunner([]fakeBackfillStep{backfillBeginErrStep(errFakeBackfillIO)})
		if _, err := runner.loadProgress(context.Background()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadProgress = %v, want an error wrapping the begin failure", err)
		}
	})

	t.Run("seed error wraps", func(t *testing.T) {
		t.Parallel()
		runner, _ := newRunner([]fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)})
		if _, err := runner.loadProgress(context.Background()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadProgress = %v, want an error wrapping the seed failure", err)
		}
	})

	t.Run("commit error wraps", func(t *testing.T) {
		t.Parallel()
		runner, _ := newRunner([]fakeBackfillStep{
			backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
			backfillQueryStep("FOR UPDATE", lockCopy()),
			backfillCommitErrStep(errFakeBackfillIO),
		})
		if _, err := runner.loadProgress(context.Background()); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("loadProgress = %v, want an error wrapping the commit failure", err)
		}
	})

	t.Run("progress row routes the unit", func(t *testing.T) {
		t.Parallel()
		runner, fake := newRunner([]fakeBackfillStep{
			backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
			backfillQueryStep("FOR UPDATE", lockCopy()),
		})
		progress, err := runner.loadProgress(context.Background())
		if err != nil {
			t.Fatalf("loadProgress = (%+v, %v), want no error", progress, err)
		}
		if progress.phase != "copy" || progress.cursorFactID != "f9" || progress.rowsCopied != 11 || progress.deltasReplayed != 5 || progress.indexesBuilt != 2 {
			t.Fatalf("loadProgress = %+v, want the locked row", progress)
		}
		if fake.commits != 1 {
			t.Fatalf("loadProgress commits = %d, want 1", fake.commits)
		}
	})
}

func TestLoadAndLockPartitionProgressUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		steps     []fakeBackfillStep
		wantErrIs error
		wantText  string
	}{
		{
			name:      "seed error wraps",
			steps:     []fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "lock query error wraps",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryErrStep("FOR UPDATE", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "lock iteration error wraps",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", &fakeBackfillRows{queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "missing progress row fails closed",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", &fakeBackfillRows{}),
			},
			wantText: "missing progress row",
		},
		{
			name: "scan error wraps",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", &fakeBackfillRows{data: [][]any{{"copy"}}, scanErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "post-scan iteration error wraps",
			steps: []fakeBackfillStep{
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", &fakeBackfillRows{data: [][]any{{"copy", "", int64(0), int64(0), int64(0)}}, queryErr: errFakeBackfillIO}),
			},
			wantErrIs: errFakeBackfillIO,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			tx, err := fake.Begin(context.Background())
			if err != nil {
				t.Fatalf("Begin = %v, want no error", err)
			}
			_, err = loadAndLockPartitionProgress(context.Background(), tx)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("loadAndLockPartitionProgress = %v, want an error wrapping the probe failure", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("loadAndLockPartitionProgress = %v, want an error containing %q", err, tc.wantText)
			}
		})
	}
}

func backfillUnitRunner(fake *fakeBackfillDB) *partitionBackfillRunner {
	return &partitionBackfillRunner{beginner: fake, database: fake, target: backfillStageTarget(), config: Config{}.withDefaults()}
}

func TestRunUnitDispatchesPhases(t *testing.T) {
	t.Parallel()

	t.Run("progress error returns no phase", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillBeginErrStep(errFakeBackfillIO)}}
		done, phase, err := backfillUnitRunner(fake).runUnit(context.Background(), &Report{})
		if !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("runUnit = (%v, %q, %v), want an error wrapping the progress failure", done, phase, err)
		}
		if done || phase != "" {
			t.Fatalf("runUnit = (%v, %q, %v), want no completion and no phase", done, phase, err)
		}
	})

	t.Run("unknown phase fails closed", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
			backfillQueryStep("FOR UPDATE", backfillLockRows("bogus", "", 0, 0, 0)),
		}}
		done, phase, err := backfillUnitRunner(fake).runUnit(context.Background(), &Report{})
		if err == nil || !strings.Contains(err.Error(), `unexpected phase "bogus"`) {
			t.Fatalf("runUnit = (%v, %q, %v), want the unexpected-phase error", done, phase, err)
		}
		if done || phase != "" {
			t.Fatalf("runUnit = (%v, %q, %v), want no completion and no phase", done, phase, err)
		}
	})

	t.Run("copy phase routes one unit", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: backfillCopySuccessSteps()}
		report := &Report{}
		done, phase, err := backfillUnitRunner(fake).runUnit(context.Background(), report)
		if err != nil {
			t.Fatalf("runUnit = (%v, %q, %v), want no error", done, phase, err)
		}
		if done || phase != factRecordsPartitionPhaseCopy {
			t.Fatalf("runUnit = (%v, %q, %v), want an incomplete copy unit", done, phase, err)
		}
		if report.RowsCopied != 3 || report.CursorFactID != "f3" {
			t.Fatalf("runUnit report = %+v, want three copied rows at f3", report)
		}
	})
}
