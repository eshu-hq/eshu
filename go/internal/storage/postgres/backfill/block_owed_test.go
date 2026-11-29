// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"bytes"
	"context"
	"log"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// owedSeamSleep makes each seam call take a measurable wall time, so the
// owed_seconds fields can be pinned against the seam rather than read as 0.
const owedSeamSleep = 15 * time.Millisecond

// runOwedBlockPass runs the whole pass with the given seam and returns the
// fanin and write_batches block log fields.
func runOwedBlockPass(t *testing.T, seam func(context.Context, db.ExecQueryer, []ScopeGenerationPartition) error) (fanin, batches map[string]string) {
	t.Helper()
	store, _ := newBlockPassStore(t)
	store.RecordReopenOwed = seam
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	var buf bytes.Buffer
	log.SetOutput(&buf)
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want nil", err)
	}
	output := buf.String()
	return blockLogFields(t, output, "fanin"), blockLogFields(t, output, "write_batches")
}

func owedSecondsField(t *testing.T, block string, fields map[string]string) float64 {
	t.Helper()
	raw, ok := fields["owed_seconds"]
	if !ok {
		t.Fatalf("%s block line has no owed_seconds field: %v", block, fields)
	}
	seconds, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("%s owed_seconds = %q, want %%.2f seconds", block, raw)
	}
	return seconds
}

// TestBlockLinesCarryOwedRecordedAndSeconds pins the #11728 F2 owed fields on
// the operator block lines: the fanin block reports site A (the pre-fan-in
// autocommit call: partitions sent and its wall time) and the write_batches
// block reports site B (partitions owed inside the batch transactions and the
// seam time summed across the batch workers).
func TestBlockLinesCarryOwedRecordedAndSeconds(t *testing.T) {
	var mu sync.Mutex
	siteA, siteB := 0, 0
	fanin, batches := runOwedBlockPass(t, func(_ context.Context, database db.ExecQueryer, partitions []ScopeGenerationPartition) error {
		time.Sleep(owedSeamSleep)
		mu.Lock()
		defer mu.Unlock()
		if _, inTx := database.(db.Transaction); inTx {
			siteB += len(partitions)
		} else {
			siteA += len(partitions)
		}
		return nil
	})
	if siteA != 2 || siteB == 0 {
		t.Fatalf("seam saw site A %d and site B %d partitions; the fixture must exercise both", siteA, siteB)
	}
	if got := fanin["owed_recorded"]; got != strconv.Itoa(siteA) {
		t.Errorf("fanin owed_recorded = %q, want %d (site A partitions)", got, siteA)
	}
	if got := batches["owed_recorded"]; got != strconv.Itoa(siteB) {
		t.Errorf("write_batches owed_recorded = %q, want %d (site B partitions)", got, siteB)
	}
	if got := owedSecondsField(t, "fanin", fanin); got < owedSeamSleep.Seconds()-0.005 {
		t.Errorf("fanin owed_seconds = %.3f, want >= the site A seam wall time %.3f", got, owedSeamSleep.Seconds())
	}
	if got := owedSecondsField(t, "write_batches", batches); got < owedSeamSleep.Seconds()-0.005 {
		t.Errorf("write_batches owed_seconds = %.3f, want >= the summed site B seam time %.3f", got, owedSeamSleep.Seconds())
	}
}

// TestBlockLinesReportZeroOwedWithoutSeam pins the no-consumer callers
// (bootstrap-index, targeted pass): both owed fields are present and zero.
func TestBlockLinesReportZeroOwedWithoutSeam(t *testing.T) {
	fanin, batches := runOwedBlockPass(t, nil)
	for block, fields := range map[string]map[string]string{"fanin": fanin, "write_batches": batches} {
		if got := fields["owed_recorded"]; got != "0" {
			t.Errorf("%s owed_recorded = %q, want 0", block, got)
		}
		if got := owedSecondsField(t, block, fields); got != 0 {
			t.Errorf("%s owed_seconds = %.2f, want 0", block, got)
		}
	}
}

// TestBlockLinesReportOwedFieldsOnEmptyCorpus pins the zero-repository edge:
// when no active repository generation exists the write_batches block ends on
// the empty path, and it must still carry both documented owed fields (0) so a
// log parser sees the same field set as on every other path.
func TestBlockLinesReportOwedFieldsOnEmptyCorpus(t *testing.T) {
	store, database := newBlockPassStore(t)
	database.activeGens = nil
	original := log.Writer()
	t.Cleanup(func() { log.SetOutput(original) })
	var buf bytes.Buffer
	log.SetOutput(&buf)
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v, want nil", err)
	}
	batches := blockLogFields(t, buf.String(), "write_batches")
	if batches["batches"] != "0" {
		t.Fatalf("write_batches batches = %q, want 0 (the fixture must take the empty path): %v", batches["batches"], batches)
	}
	if got := batches["owed_recorded"]; got != "0" {
		t.Errorf("write_batches owed_recorded = %q, want 0 on the empty path", got)
	}
	if got := owedSecondsField(t, "write_batches", batches); got != 0 {
		t.Errorf("write_batches owed_seconds = %.2f, want 0 on the empty path", got)
	}
}
