// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"testing"
)

// Offline unit tests for the index-phase finish: the FK NOT VALID builds,
// the ANALYZE, and the advance to delta_drain.

func TestFinishPartitionIndexPhaseUnit(t *testing.T) {
	t.Parallel()

	t.Run("foreign-key probe error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{backfillQueryErrStep("pg_constraint", errFakeBackfillIO)}}
		_, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{})
		if !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the probe failure", err)
		}
	})

	t.Run("missing foreign keys build one per unit", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			backfillExecStep("lock_timeout", 0),
			backfillExecStep("ADD CONSTRAINT", 0),
			backfillExecStep("indexes_built", 1),
		}}
		report := &Report{}
		done, phase, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, report)
		if err != nil {
			t.Fatalf("finishPartitionIndexPhase = (%v, %q, %v), want no error", done, phase, err)
		}
		if done || phase != factRecordsPartitionPhaseIndexes {
			t.Fatalf("finishPartitionIndexPhase = (%v, %q, %v), want an incomplete indexes unit", done, phase, err)
		}
		if report.IndexesBuilt != 1 {
			t.Fatalf("finishPartitionIndexPhase report = %+v, want one built key", report)
		}
	})

	t.Run("lock wait error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			backfillExecErrStep("lock_timeout", errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the lock failure", err)
		}
	})

	t.Run("add-constraint error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			backfillExecStep("lock_timeout", 0),
			backfillExecErrStep("ADD CONSTRAINT", errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the add failure", err)
		}
	})

	t.Run("key progress error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			backfillExecStep("lock_timeout", 0),
			backfillExecStep("ADD CONSTRAINT", 0),
			backfillExecErrStep("indexes_built", errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the progress failure", err)
		}
	})

	t.Run("key commit error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", &fakeBackfillRows{}),
			backfillExecStep("lock_timeout", 0),
			backfillExecStep("ADD CONSTRAINT", 0),
			backfillExecStep("indexes_built", 1),
			backfillCommitErrStep(errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the commit failure", err)
		}
	})

	t.Run("analyze statement_timeout clear error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillExecErrStep("SET LOCAL statement_timeout = 0", errFakeBackfillIO),
		}}
		if done, phase, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); done || phase != "" || !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = (%v, %q, %v), want (false, \"\", wrapped timeout clear failure)", done, phase, err)
		}
	})

	t.Run("analyze error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecErrStep("ANALYZE", errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the analyze failure", err)
		}
	})

	t.Run("phase advance error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecStep("ANALYZE", 0),
			backfillExecErrStep("SET phase", errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the advance failure", err)
		}
	})

	t.Run("advance commit error wraps", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecStep("ANALYZE", 0),
			backfillExecStep("SET phase", 1),
			backfillCommitErrStep(errFakeBackfillIO),
		}}
		if _, _, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, &Report{}); !errors.Is(err, errFakeBackfillIO) {
			t.Fatalf("finishPartitionIndexPhase = %v, want an error wrapping the commit failure", err)
		}
	})

	t.Run("validated keys analyze and advance to delta_drain", func(t *testing.T) {
		t.Parallel()
		fake := &fakeBackfillDB{steps: []fakeBackfillStep{
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillQueryStep("pg_constraint", fakeBackfillRow(true)),
			backfillExecStep("SET LOCAL statement_timeout = 0", 0),
			backfillExecStep("ANALYZE", 0),
			backfillExecStep("SET phase", 1),
		}}
		report := &Report{}
		done, phase, err := backfillUnitRunner(fake).finishPartitionIndexPhase(context.Background(), fake, report)
		if err != nil {
			t.Fatalf("finishPartitionIndexPhase = (%v, %q, %v), want no error", done, phase, err)
		}
		if done || phase != factRecordsPartitionPhaseDeltaDrain {
			t.Fatalf("finishPartitionIndexPhase = (%v, %q, %v), want the delta_drain advance", done, phase, err)
		}
	})
}
