// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// Offline unit tests for the validate_fks phase: the missing-key failure,
// the validated skip, the 23503 drain-and-retry cycle (with a failing flip),
// and every error wrap asserted with errors.Is.

func backfillValidateRunner(fake *fakeBackfillDB) *partitionBackfillRunner {
	return &partitionBackfillRunner{beginner: fake, database: fake, target: backfillStageTarget(), config: Config{}.withDefaults()}
}

func backfillValidateLock() []fakeBackfillStep {
	return []fakeBackfillStep{
		backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
		backfillQueryStep("FOR UPDATE", backfillLockRows("validate_fks", "", 0, 0, 0)),
	}
}

func TestRunValidateFKsUnit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		steps     []fakeBackfillStep
		wantDone  bool
		wantPhase string
		wantErrIs error
		wantText  string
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
			name: "key probe error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryErrStep("pg_constraint", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "missing key fails closed",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			),
			wantText: "is missing",
		},
		{
			name: "validated keys advance to verify",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillExecStep("SET phase", 1),
			),
			wantPhase: factRecordsPartitionPhaseVerify,
		},
		{
			name: "unvalidated keys validate then advance",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("VALIDATE CONSTRAINT", 0),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecStep("VALIDATE CONSTRAINT", 0),
				backfillExecStep("SET phase", 1),
			),
			wantPhase: factRecordsPartitionPhaseVerify,
		},
		{
			name: "statement_timeout clear error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecErrStep("SET LOCAL statement_timeout = 0", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "foreign-key build error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecErrStep("VALIDATE CONSTRAINT", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "validation conflict drains for another cycle",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecErrStep("VALIDATE CONSTRAINT", &pgconn.PgError{Code: "23503", Message: "conflict"}),
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", backfillLockRows("validate_fks", "", 0, 0, 0)),
				backfillExecStep("SET phase", 1),
			),
			wantPhase: factRecordsPartitionPhaseDeltaDrain,
		},
		{
			name: "drain flip error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(false)),
				backfillExecStep("SET LOCAL statement_timeout = 0", 0),
				backfillExecErrStep("VALIDATE CONSTRAINT", &pgconn.PgError{Code: "23503", Message: "conflict"}),
				backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
				backfillQueryStep("FOR UPDATE", backfillLockRows("validate_fks", "", 0, 0, 0)),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "advance error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillExecErrStep("SET phase", errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
		{
			name: "advance commit error wraps",
			steps: append(backfillValidateLock(),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
				backfillExecStep("SET phase", 1),
				backfillCommitErrStep(errFakeBackfillIO),
			),
			wantErrIs: errFakeBackfillIO,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBackfillDB{steps: tc.steps}
			report := &Report{}
			done, phase, err := backfillValidateRunner(fake).runValidateFKsUnit(context.Background(), report)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("runValidateFKsUnit = (%v, %q, %v), want an error wrapping the failure", done, phase, err)
				}
				if done {
					t.Fatalf("runValidateFKsUnit done = true on error, want false")
				}
				return
			}
			if tc.wantText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("runValidateFKsUnit = (%v, %q, %v), want an error containing %q", done, phase, err, tc.wantText)
				}
				return
			}
			if err != nil {
				t.Fatalf("runValidateFKsUnit = (%v, %q, %v), want no error", done, phase, err)
			}
			if done != tc.wantDone || phase != tc.wantPhase {
				t.Fatalf("runValidateFKsUnit = (%v, %q, %v), want (%v, %q)", done, phase, err, tc.wantDone, tc.wantPhase)
			}
		})
	}
}

func TestPartitionFKStateUnit(t *testing.T) {
	t.Parallel()
	target := backfillStageTarget()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("pg_constraint", errFakeBackfillIO)}}
		if _, _, err := partitionFKState(context.Background(), fake, target, "k"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("partitionFKState = %v, want an error wrapping the failure", err)
		}
	})

	t.Run("iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{queryErr: errFakeBackfillIO}),
		}}
		if _, _, err := partitionFKState(context.Background(), fake, target, "k"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("partitionFKState = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("absent key reports missing", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("pg_constraint", &fakeBackfillRows{})}}
		validated, exists, err := partitionFKState(context.Background(), fake, target, "k")
		if err != nil {
			t.Fatalf("partitionFKState = (%v, %v, %v), want no error", validated, exists, err)
		}
		if validated || exists {
			t.Fatalf("partitionFKState = (%v, %v, %v), want (false, false)", validated, exists, err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{data: [][]any{{"not-a-bool"}}}),
		}}
		if _, _, err := partitionFKState(context.Background(), fake, target, "k"); err == nil {
			t.Fatal("partitionFKState with an unscannable row = nil, want an error")
		}
	})

	t.Run("post-scan iteration error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{data: [][]any{{true}}, queryErr: errFakeBackfillIO}),
		}}
		if _, _, err := partitionFKState(context.Background(), fake, target, "k"); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("partitionFKState = %v, want an error wrapping the iteration failure", err)
		}
	})

	t.Run("validated and unvalidated keys report their state", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			row       *fakeBackfillRows
			validated bool
		}{
			{fakeBackfillRow(true), true},
			{fakeBackfillRow(false), false},
		} {
			fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryStep("pg_constraint", tc.row)}}
			validated, exists, err := partitionFKState(context.Background(), fake, target, "k")
			if err != nil {
				t.Fatalf("partitionFKState = (%v, %v, %v), want no error", validated, exists, err)
			}
			if validated != tc.validated || !exists {
				t.Fatalf("partitionFKState = (%v, %v, %v), want (%v, true)", validated, exists, err, tc.validated)
			}
		}
	})
}

func TestFlipPartitionPhaseUnit(t *testing.T) {
	t.Parallel()

	flipSteps := func() []fakeBackfillStep {
		return []fakeBackfillStep{
			backfillExecStep("INSERT INTO fact_records_partition_backfill_progress", 1),
			backfillQueryStep("FOR UPDATE", backfillLockRows("verify", "", 0, 0, 0)),
			backfillExecStep("SET phase", 1),
		}
	}

	t.Run("begin error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillBeginErrStep(errFakeBackfillIO)}}
		if err := flipPartitionPhase(context.Background(), fake, factRecordsPartitionPhaseDeltaDrain); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("flipPartitionPhase = %v, want an error wrapping the begin failure", err)
		}
	})

	t.Run("seed error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillExecErrStep("INSERT INTO fact_records_partition_backfill_progress", errFakeBackfillIO)}}
		if err := flipPartitionPhase(context.Background(), fake, factRecordsPartitionPhaseDeltaDrain); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("flipPartitionPhase = %v, want an error wrapping the seed failure", err)
		}
	})

	t.Run("advance error wraps", func(t *testing.T) {
		t.Parallel()
		steps := flipSteps()
		steps[2] = backfillExecErrStep("SET phase", errFakeBackfillIO)
		fake := &fakeBackfillDB{steps: steps}
		if err := flipPartitionPhase(context.Background(), fake, factRecordsPartitionPhaseDeltaDrain); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("flipPartitionPhase = %v, want an error wrapping the advance failure", err)
		}
	})

	t.Run("commit error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: append(flipSteps(), backfillCommitErrStep(errFakeBackfillIO))}
		if err := flipPartitionPhase(context.Background(), fake, factRecordsPartitionPhaseDeltaDrain); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("flipPartitionPhase = %v, want an error wrapping the commit failure", err)
		}
	})

	t.Run("flip moves the progress row", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: flipSteps()}
		if err := flipPartitionPhase(context.Background(), fake, factRecordsPartitionPhaseDeltaDrain); err != nil {
			t.Fatalf("flipPartitionPhase = %v, want nil", err)
		}
		if fake.begins != 1 {
			t.Fatalf("flipPartitionPhase begins = %d, want exactly one fresh transaction", fake.begins)
		}
	})
}
