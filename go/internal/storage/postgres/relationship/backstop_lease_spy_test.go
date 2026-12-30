// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// ExecLockedWriteBatch counts the partition lease batch by its summary and
// sends it.
func (s *querySpyDB) ExecLockedWriteBatch(ctx context.Context, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	switch batch.Summary {
	case intents.PartitionLeaseClaimSummary:
		s.claimBatches.Add(1)
	case intents.PartitionLeaseReleaseSummary:
		s.releaseBatches.Add(1)
	}
	return s.SQLDB.ExecLockedWriteBatch(ctx, batch)
}

// resetLeaseCounts zeroes the lease handle's counters between backstop passes.
func (s *querySpyDB) resetLeaseCounts() {
	s.txBegins.Store(0)
	s.claimBatches.Store(0)
	s.releaseBatches.Store(0)
}

// requireBackstopLeaseBatches pins one backstop pass's lease traffic: exactly
// one claim batch and one release batch per shard, and no round-trip
// transaction on the lease handle.
func requireBackstopLeaseBatches(t *testing.T, pass string, leaseSpy *querySpyDB, shardCount int64) {
	t.Helper()
	if got := leaseSpy.claimBatches.Load(); got != shardCount {
		t.Fatalf("%s sent %d lease claim batches, want %d (one per shard)", pass, got, shardCount)
	}
	if got := leaseSpy.releaseBatches.Load(); got != shardCount {
		t.Fatalf("%s sent %d lease release batches, want %d (one per shard)", pass, got, shardCount)
	}
	if got := leaseSpy.txBegins.Load(); got != 0 {
		t.Fatalf("%s opened %d round-trip transactions on the lease handle, want 0", pass, got)
	}
}
