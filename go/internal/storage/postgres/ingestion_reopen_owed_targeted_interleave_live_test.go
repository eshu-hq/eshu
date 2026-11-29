// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11728 family 1b targeted-versus-whole interleave: on real Postgres a whole maintenance pass and three partition-scoped passes run at once over the same changed partitions for ten rounds, each writing site A and site B owed rows and deleting the ones its reopen replays; no pass fails (no 40P01), every changed partition's items end each round reopened or owed (no lost replay), and drained whole passes empty the owed table; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"
)

// targetedInterleaveChanged is the number of partitions each round changes
// (memo rows deleted, as after a new generation), below the wave budget of
// floor(25/2) so the whole pass admits every miss in the round.
const targetedInterleaveChanged = 9

// targetedInterleaveOwed is the targeted passes' owed partitions: three
// passes over overlapping thirds of the changed partitions.
func targetedInterleaveOwed() [][]OwedPartition {
	part := func(i int) OwedPartition {
		return OwedPartition{ScopeID: fmt.Sprintf("git:f2-%02d", i), GenerationID: fmt.Sprintf("gen-f2-%02d", i)}
	}
	return [][]OwedPartition{
		{part(0), part(1), part(2), part(3)},
		{part(3), part(4), part(5), part(6)},
		{part(6), part(7), part(8), part(0)},
	}
}

// settleTargetedInterleave runs drained whole passes until the owed table is
// empty, failing after maxPasses.
func settleTargetedInterleave(t *testing.T, ctx context.Context, database *sql.DB, store IngestionStore, at time.Time, maxPasses int) {
	t.Helper()
	for n := 0; n < maxPasses; n++ {
		passAt := at.Add(time.Duration(n) * time.Minute)
		drainOwedLive(t, ctx, database, passAt)
		store.Now = func() time.Time { return passAt }
		if err := store.RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
			t.Fatalf("settling whole pass %d: %v", n, err)
		}
		if f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`) == 0 {
			return
		}
	}
	t.Fatalf("owed rows after %d drained whole passes = %d, want 0", maxPasses,
		f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`))
}

// TestMaintenanceReopenOwedTargetedVersusWholeInterleaveLive runs, each
// round, one whole maintenance pass and three partition-scoped passes at
// once on their own connections over the same changed partitions. Every
// pass writes owed rows (site B in its batches, site A before its memo
// publish) and its reopen deletes the rows it replayed, so the owed writers
// and deleters of both pass kinds interleave on the same keys. No pass may
// fail (a 40P01 deadlock would), and every item of a changed partition must
// end the round reopened or owed. After the rounds, drained whole passes
// must empty the owed table.
func TestMaintenanceReopenOwedTargetedVersusWholeInterleaveLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 targeted interleave proof")
	}
	ctx := context.Background()
	database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	seedF2LiveCorpus(t, ctx, database, at)
	// The targeted catalog guard needs a memo baseline: settle the corpus
	// with whole passes first.
	settleTargetedInterleave(t, ctx, database, NewIngestionStore(SQLDB{DB: database}), at, 6)

	conns := make([]*sql.DB, 4)
	for i := range conns {
		conns[i] = openReducerFairnessClaimerDB(t, ctx, targetDSN)
	}
	owedSets := targetedInterleaveOwed()
	const rounds = 10
	for round := 0; round < rounds; round++ {
		roundAt := at.Add(time.Duration(round+1) * time.Hour)
		drainOwedLive(t, ctx, database, roundAt)
		for _, stmt := range []string{
			`UPDATE fact_work_items SET reopened_at = NULL WHERE scope_id LIKE 'git:f2-%'`,
			fmt.Sprintf(`DELETE FROM deferred_backfill_partition_memo WHERE scope_id IN (SELECT format('git:f2-%%s', lpad(i::text, 2, '0')) FROM generate_series(0, %d) AS i)`,
				targetedInterleaveChanged-1),
		} {
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("round %d reset: %v", round, err)
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(conns))
		start := make(chan struct{})
		for k, conn := range conns {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				store := NewIngestionStore(SQLDB{DB: conn})
				store.Now = func() time.Time { return roundAt.Add(time.Duration(k) * time.Second) }
				if k == 0 {
					errs <- store.RunDeferredRelationshipMaintenance(ctx, nil, nil)
					return
				}
				_, err := store.RunDeferredRelationshipMaintenanceForPartitions(ctx, nil, nil, owedSets[k-1])
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if isDeadlock(err) {
				t.Fatalf("round %d: 40P01 between the targeted and whole passes: %v", round, err)
			}
			if err != nil {
				t.Fatalf("round %d concurrent pass error = %v", round, err)
			}
		}
		dropped := f2LiveCount(t, ctx, database, fmt.Sprintf(`
SELECT count(*) FROM fact_work_items AS work
WHERE work.scope_id IN (SELECT format('git:f2-%%s', lpad(i::text, 2, '0')) FROM generate_series(0, %d) AS i)
  AND work.domain IN ('deployment_mapping', 'code_import_repo_edge')
  AND work.reopened_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM deferred_maintenance_reopen_owed AS owed
      WHERE owed.domain = work.domain AND owed.scope_id = work.scope_id AND owed.generation_id = work.generation_id)`,
			targetedInterleaveChanged-1))
		if dropped != 0 {
			t.Fatalf("round %d: %d items of changed partitions neither reopened nor owed: a replay was lost", round, dropped)
		}
	}
	settleTargetedInterleave(t, ctx, database, NewIngestionStore(SQLDB{DB: database}), at.Add(time.Duration(rounds+1)*time.Hour), 6)
}
