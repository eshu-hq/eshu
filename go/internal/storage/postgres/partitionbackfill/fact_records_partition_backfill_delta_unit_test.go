// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Offline unit tests for the delta_drain phase: every error check in
// runDeltaUnit gets a failing script, both sides of the empty-batch branch
// run, the replay helper proves its upsert/delete order, and the pure key
// helpers pin dedupe, column rendering, and literal formatting.

func backfillDeltaSuccessSteps() []fakeBackfillStep {
	return []fakeBackfillStep{
		backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
		backfillQueryStep("FOR UPDATE", backfillLockRows("delta_drain", "", 0, 0, 0)),
		backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}, {int64(2), "code", "f1"}, {int64(3), "supply_chain", "f2"}}}),
		backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 2),
		backfillExecStep("USING unnest", 1),
		backfillExecStep("DELETE FROM fact_records_partition_delta", 3),
		backfillExecStep("deltas_replayed", 1),
	}
}

func TestRunDeltaUnit(t *testing.T) {
	t.Parallel()

	seed := backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1)
	lockDrain := func() fakeBackfillStep {
		return backfillQueryStep("FOR UPDATE", backfillLockRows("delta_drain", "", 0, 0, 0))
	}

	for _, tc := range []struct {
		name       string
		steps      []fakeBackfillStep
		wantDone   bool
		wantPhase  string
		wantDeltas int64
		wantErrIs  error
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
				backfillQueryStep("FOR UPDATE", backfillLockRows("copy", "", 0, 0, 0)),
			},
			wantPhase: factRecordsPartitionPhaseCopy,
		},
		{
			name:      "batch select error wraps",
			steps:     []fakeBackfillStep{seed, lockDrain(), backfillQueryErrStep("ORDER BY seq ASC", errFakeBackfillIO)},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "empty delta table advances to validate_fks",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{}),
				backfillExecStep("SET phase", 1),
			},
			wantPhase: factRecordsPartitionPhaseValidateFKs,
		},
		{
			name: "empty advance error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{}),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "empty advance commit error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{}),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "replay error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}}),
				backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "consumed-seq delete error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}}),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("USING unnest", 0),
				backfillExecErrStep("DELETE FROM fact_records_partition_delta", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "progress update error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}}),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("USING unnest", 0),
				backfillExecStep("DELETE FROM fact_records_partition_delta", 1),
				backfillExecErrStep("deltas_replayed", errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "batch commit error wraps",
			steps: []fakeBackfillStep{
				seed, lockDrain(),
				backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}}),
				backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
				backfillExecStep("USING unnest", 0),
				backfillExecStep("DELETE FROM fact_records_partition_delta", 1),
				backfillExecStep("deltas_replayed", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			},
			wantErrIs: errFakeBackfillIO,
		},
		{
			name:       "batch replays keys and deletes exactly the read seqs",
			steps:      backfillDeltaSuccessSteps(),
			wantPhase:  factRecordsPartitionPhaseDeltaDrain,
			wantDeltas: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			report := &Report{}
			done, phase, err := backfillUnitRunner(fake).runDeltaUnit(context.Background(), report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("runDeltaUnit = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("runDeltaUnit done = true on error, want false")
				}
				return
			}
			if err != nil {
				t.Fatalf("runDeltaUnit = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("runDeltaUnit = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
			if report.DeltasReplayed != tc.wantDeltas {
				t.Fatalf("runDeltaUnit report = %+v, want %d replayed deltas", report, tc.wantDeltas)
			}
		})
	}
}

func TestSelectPartitionDeltaBatchUnit(t *testing.T) {
	t.Parallel()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("ORDER BY seq ASC", errFakeBackfillIO)}}
		if _, _, err := selectPartitionDeltaBatch(context.Background(), fake, 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionDeltaBatch = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}, scanErr: errFakeBackfillIO}),
		}}
		if _, _, err := selectPartitionDeltaBatch(context.Background(), fake, 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionDeltaBatch = %v, want an error wrapping the scan failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(1), "code", "f1"}}, queryErr: errFakeBackfillIO}),
		}}
		if _, _, err := selectPartitionDeltaBatch(context.Background(), fake, 10); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("selectPartitionDeltaBatch = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("batch returns seqs with keys", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("ORDER BY seq ASC", &fakeBackfillRows{data: [][]any{{int64(4), "code", "f1"}, {int64(9), "operations", "f2"}}}),
		}}
		seqs, keys, err := selectPartitionDeltaBatch(context.Background(), fake, 10)
		if err != nil {
			t.Fatalf("selectPartitionDeltaBatch = (%v, %v, %v), want no error", seqs, keys, err)
		}
		if len(seqs) != 2 || seqs[0] != 4 || seqs[1] != 9 {
			t.Fatalf("selectPartitionDeltaBatch seqs = %v, want [4 9]", seqs)
		}
		if len(keys) != 2 || keys[0] != (partitionDeltaKey{family: "code", factID: "f1"}) || keys[1] != (partitionDeltaKey{family: "operations", factID: "f2"}) {
			t.Fatalf("selectPartitionDeltaBatch keys = %v, want the decoded keys", keys)
		}
	})
}

func TestDeduplicatePartitionDeltaKeysUnit(t *testing.T) {
	t.Parallel()

	keys := []partitionDeltaKey{{family: "code", factID: "f1"}, {family: "code", factID: "f1"}, {family: "supply_chain", factID: "f2"}}
	got := deduplicatePartitionDeltaKeys(keys)
	if len(got) != 2 || got[0] != keys[0] || got[1] != keys[2] {
		t.Fatalf("deduplicatePartitionDeltaKeys = %v, want first-seen order without repeats", got)
	}
	if got := deduplicatePartitionDeltaKeys(nil); len(got) != 0 {
		t.Fatalf("deduplicatePartitionDeltaKeys(nil) = %v, want empty", got)
	}
}

func TestReplayPartitionDeltaKeysUnit(t *testing.T) {
	t.Parallel()

	t.Run("empty keys skip both statements", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{}
		if err := replayPartitionDeltaKeys(context.Background(), fake, backfillStageTarget(), nil); err != nil {
			t.Fatalf("replayPartitionDeltaKeys(nil) = %v, want nil", err)
		}
		if len(fake.execs) != 0 {
			t.Fatalf("replayPartitionDeltaKeys(nil) issued %d execs, want none", len(fake.execs))
		}
	})

	t.Run("upsert error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", errFakeBackfillIO)}}
		keys := []partitionDeltaKey{{family: "code", factID: "f1"}}
		if err := replayPartitionDeltaKeys(context.Background(), fake, backfillStageTarget(), keys); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("replayPartitionDeltaKeys = %v, want an error wrapping the upsert failure", err)
		}
	})

	t.Run("remove error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
			backfillExecErrStep("USING unnest", errFakeBackfillIO),
		}}
		keys := []partitionDeltaKey{{family: "code", factID: "f1"}}
		if err := replayPartitionDeltaKeys(context.Background(), fake, backfillStageTarget(), keys); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("replayPartitionDeltaKeys = %v, want an error wrapping the remove failure", err)
		}
	})

	t.Run("upsert precedes the live-absent remove", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillExecStep("ON CONFLICT (domain_family, fact_id) DO UPDATE", 1),
			backfillExecStep("USING unnest", 0),
		}}
		keys := []partitionDeltaKey{{family: "code", factID: "f1"}}
		if err := replayPartitionDeltaKeys(context.Background(), fake, backfillStageTarget(), keys); err != nil {
			t.Fatalf("replayPartitionDeltaKeys = %v, want nil", err)
		}
		if len(fake.execs) != 2 {
			t.Fatalf("replayPartitionDeltaKeys issued %d execs, want upsert plus remove", len(fake.execs))
		}
		if !strings.Contains(fake.execs[0], "DO UPDATE") || !strings.Contains(fake.execs[1], "NOT EXISTS") {
			t.Fatalf("replayPartitionDeltaKeys execs = %q, want upsert then remove", fake.execs)
		}
	})
}

func TestPartitionKeyColumnHelpersUnit(t *testing.T) {
	t.Parallel()

	if got := joinPartitionColumns(nil); got != "" {
		t.Fatalf("joinPartitionColumns(nil) = %q, want empty", got)
	}
	if got := joinPartitionColumns([]string{"a"}); got != "a" {
		t.Fatalf("joinPartitionColumns([a]) = %q, want a", got)
	}
	if got := joinPartitionColumns([]string{"a", "b", "c"}); got != "a, b, c" {
		t.Fatalf("joinPartitionColumns = %q, want comma-separated", got)
	}
	qualified := partitionFactColumnsWithTable("f")
	cols := strings.Split(qualified, ", ")
	if len(cols) != 18 {
		t.Fatalf("partitionFactColumnsWithTable renders %d columns, want 18", len(cols))
	}
	for _, col := range cols {
		if !strings.HasPrefix(col, "f.") {
			t.Fatalf("partitionFactColumnsWithTable column %q lacks the table alias", col)
		}
	}
}
