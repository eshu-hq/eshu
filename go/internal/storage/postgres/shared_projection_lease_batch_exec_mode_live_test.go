// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// TestPartitionLeaseBatchSimpleProtocolFailsClosedAgainstPostgres proves the
// claim and release fail closed under default_query_exec_mode=simple_protocol
// (#12568). In that mode pgx would join the batch into one simple Query, a
// wire shape no lease proof ran, so both calls must return
// db.ErrLockedWriteBatchUnsupported without sending a statement: the write
// counter does not move, no lease row is owned, and the pooled connection is
// neither discarded nor replaced.
func TestPartitionLeaseBatchSimpleProtocolFailsClosedAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the partition lease simple-protocol proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	proof := openLeaseBatchProofDBMode(ctx, t, dsn, "simple_protocol")
	store := intentsstore.NewSharedIntentStore(SQLDB{DB: proof.pool})
	const domain = "lease-batch-simple-proof-domain"
	const owner = "lease-batch-simple-proof-owner"
	dials := proof.dials.Load()

	writes := proof.writes.Load()
	claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
	if claimed {
		t.Fatal("claim reported claimed under simple_protocol")
	}
	if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("claim error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if got := proof.writes.Load(); got != writes {
		t.Fatalf("claim moved the write counter from %d to %d, want unchanged", writes, got)
	}

	writes = proof.writes.Load()
	if err := store.ReleasePartitionLease(ctx, domain, 0, 4, owner); !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("release error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if got := proof.writes.Load(); got != writes {
		t.Fatalf("release moved the write counter from %d to %d, want unchanged", writes, got)
	}

	if got := proof.ownedLeases(ctx, t, domain); got != 0 {
		t.Fatalf("owned lease rows under simple_protocol = %d, want 0", got)
	}
	// The refused release must leave its connection pooled and usable: a
	// follow-up query on the pool succeeds without a new dial.
	var one int
	if err := proof.pool.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("follow-up SELECT 1 on proof pool = %d, %v; want 1, nil", one, err)
	}
	if got := proof.dials.Load(); got != dials {
		t.Fatalf("connection dials = %d, want %d: a refused batch discarded its connection", got, dials)
	}
}
