// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file holds the two backfill-side writers of the maintenance reopen
// owed set (#11728 F2). The whole pass publishes partition memo rows in its
// fan-in and opens the reopen transaction only afterwards, so a failure
// between the two (the reopen transaction, a later fan-in partition, or a
// process death) used to leave a memo row and no record of the replay it
// owed: the next pass memo-skipped the partition for good. The invariant
// these writers keep is that no memo row of a whole pass is published before
// its partition's owed rows commit.
//
// Both writers only insert (ON CONFLICT DO NOTHING in the root
// implementation), never delete or lock an existing owed row, and send their
// partitions in (scope_id, generation_id) order. The reopen transaction
// clears the rows once it replays them. Store.RecordReopenOwed is set by the
// root RunDeferredRelationshipMaintenance and by the root targeted store
// (#11728 family 1b); it is nil for bootstrap-index, so both writers record
// nothing there.

// RecordReopenOwedBeforeFanIn is site A: it records every contributing
// partition the fan-in may publish (every key of contributions not in
// unchanged; a nil unchanged means every key) on the autocommit DB handle,
// before the fan-in starts. It holds no other lock. It returns the number of
// partitions it sent; an error must stop the pass before any memo row is
// written. The whole pass calls it before publishChangedDeferredBackfillPartitions
// and the targeted pass before PublishDeferredBackfillPartitions, with its
// revised same-pass memo-hit set as unchanged.
func (s Store) RecordReopenOwedBeforeFanIn(
	ctx context.Context,
	contributions map[ScopeGenerationPartition][]string,
	unchanged map[ScopeGenerationPartition]struct{},
) (int, error) {
	if s.RecordReopenOwed == nil {
		return 0, nil
	}
	partitions := make([]ScopeGenerationPartition, 0, len(contributions))
	for partition := range contributions {
		if _, skip := unchanged[partition]; skip {
			continue
		}
		partitions = append(partitions, partition)
	}
	return s.recordReopenOwed(ctx, s.DB, partitions, "record maintenance reopen owed partitions before fan-in")
}

// recordReopenOwedInBatch is site B: as the last statement of an evidence
// batch transaction, it records the partitions that batch inserted evidence
// rows under. A memo-hit partition can gain evidence from another
// partition's facts (issue #7636); if a later batch then fails, site A never
// runs, and the next pass sees the evidence already present (zero inserted
// rows) and memo-skips the partition. Committing the owed row with the
// evidence closes that window.
func (s Store) recordReopenOwedInBatch(
	ctx context.Context,
	tx db.Transaction,
	insertedRows map[ScopeGenerationPartition]int64,
) error {
	if s.RecordReopenOwed == nil || len(insertedRows) == 0 {
		return nil
	}
	partitions := make([]ScopeGenerationPartition, 0, len(insertedRows))
	for partition, inserted := range insertedRows {
		if inserted > 0 {
			partitions = append(partitions, partition)
		}
	}
	start := time.Now()
	_, err := s.recordReopenOwed(ctx, tx, partitions, "record maintenance reopen owed partitions in evidence batch")
	if timer, ok := ctx.Value(owedTimerKey{}).(*owedTimer); ok && timer != nil {
		timer.nanos.Add(int64(time.Since(start)))
	}
	return err
}

// owedTimer sums the site B seam time across the concurrent batch workers
// for the write_batches block's owed_seconds field (#11728 F2), the same way
// argoCDProbeTimer sums the fan-in probe time. Summed worker time is not
// wall time: divide by the batch worker count to compare it with the
// block's duration_s.
type owedTimer struct {
	nanos atomic.Int64
}

type owedTimerKey struct{}

// withOwedTimer returns ctx carrying timer for the evidence batches to fill.
func withOwedTimer(ctx context.Context, timer *owedTimer) context.Context {
	return context.WithValue(ctx, owedTimerKey{}, timer)
}

// seconds reports the summed site B seam time in seconds.
func (t *owedTimer) seconds() float64 {
	return time.Duration(t.nanos.Load()).Seconds()
}

// recordReopenOwed sorts partitions by (scope_id, generation_id) and sends
// them through the seam. An empty set sends nothing.
func (s Store) recordReopenOwed(
	ctx context.Context,
	database db.ExecQueryer,
	partitions []ScopeGenerationPartition,
	what string,
) (int, error) {
	if len(partitions) == 0 {
		return 0, nil
	}
	sort.Slice(partitions, func(i, j int) bool {
		if partitions[i].ScopeID != partitions[j].ScopeID {
			return partitions[i].ScopeID < partitions[j].ScopeID
		}
		return partitions[i].GenerationID < partitions[j].GenerationID
	})
	if err := s.RecordReopenOwed(ctx, database, partitions); err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return len(partitions), nil
}

// batchOwedRecorded reports how many partitions the pass's evidence batches
// recorded as owed (site B), for the write_batches block: the partitions with
// inserted rows when the seam is set, otherwise 0.
func (s Store) batchOwedRecorded(insertedRows map[ScopeGenerationPartition]int64) int {
	if s.RecordReopenOwed == nil {
		return 0
	}
	n := 0
	for _, inserted := range insertedRows {
		if inserted > 0 {
			n++
		}
	}
	return n
}
