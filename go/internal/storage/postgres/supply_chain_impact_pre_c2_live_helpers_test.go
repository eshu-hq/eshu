// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// The openers of the proofs that model a schema from before PR-C2 (#10880): the old-writer
// fence, the backfill, drain, verification and key fill interleavings, and the
// differentials against the frozen fact statements. They read or plant finding facts in
// fact_records on purpose, which the write-stop trigger (migration 358) refuses, so the
// trigger is disabled for the whole test and re-armed (and checked) at cleanup. A proof of
// C2 code seeds with postgresproof.SeedFindingFacts instead and runs armed.
// Each helper is named in the shrink-only allowlist in
// internal/testutil/postgresproof/finding_write_stop_allowlist_test.go.

// openPreC2ReplaceSetLiveDB is openReplaceSetLiveDB for a pre-C2 proof.
func openPreC2ReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, db := openReplaceSetLiveDB(t)
	postgresproof.DisarmFindingWriteStopForTest(t, db)
	return ctx, db
}

// supportsBackfillSeedPreC2 is supportsBackfillSeed for a pre-C2 proof that plants
// finding facts after the seed. The seed runs in a scoped postgresproof.SeedFindingFacts
// window, and the window re-arms the write stop when it ends, undoing the whole-test
// disarm openPreC2ReplaceSetLiveDB set: a later raw finding-fact insert would raise
// SQLSTATE 55000. This disarms again after the seed, so the old-writer plants that
// follow run as a pre-C2 writer would.
func supportsBackfillSeedPreC2(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	supportsBackfillSeed(t, ctx, db)
	postgresproof.DisarmFindingWriteStopForTest(t, db)
}
