// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

// TestGenerationRetentionRowCountCacheVolatileMutatorsParityLive proves F1 on
// live Postgres 18: after caching a superseded generation, external mutations
// to every volatile table (obligations, reopen fingerprints/owed, consumption
// keys, work items/leases, replay events, phase repair queue) without calling
// Invalidate still produce exact EXCEPT ALL = 0/0 parity with the full 48-arm
// generationRetentionRowCountsQuery oracle, and zero volatile rows are stored
// in generation_retention_row_count_cache.
func TestGenerationRetentionRowCountCacheVolatileMutatorsParityLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()

	scopeID, genID, activeGen := "vol-scope-01", "vol-old-01", "vol-act-01"
	execSQL(t, ctx, database, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now.Add(-10*24*time.Hour))
	execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`, activeGen, scopeID, now.Add(-time.Hour))
	execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at) VALUES ($1, $2, 'snapshot', $3, $3, 'superseded', $3, $4)`, genID, scopeID, now.Add(-5*24*time.Hour), now.Add(-4*24*time.Hour))
	execSQL(t, ctx, database, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGen, scopeID)
	execSQL(t, ctx, database, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family) VALUES ('vol-f-1', $1, $2, 'repository', 'k1', 'git', 'k1', $3, $3, '{}'::jsonb, fact_domain_family('repository'))`, scopeID, genID, now)
	execSQL(t, ctx, database, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at) VALUES ('vol-wi-1', $1, $2, 'reducer', 'deployable_unit_correlation', 'succeeded', $3, $3)`, scopeID, genID, now)

	countWithCache := func() map[string]int64 {
		t.Helper()
		tx, err := SQLDB{DB: database}.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		_, perGen, _, err := retentioncache.CountRows(ctx, tx, SQLDB{DB: database}, generationRetentionRowCountCacheQueries, []string{genID}, now)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("CountRows: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return perGen[genID]
	}

	oracleSingle := func() map[string]int64 {
		t.Helper()
		rows, err := database.QueryContext(ctx, generationRetentionRowCountsQuery, []string{genID})
		if err != nil {
			t.Fatalf("oracle: %v", err)
		}
		defer rows.Close()
		out := make(map[string]int64)
		for rows.Next() {
			var g, tbl string
			var cnt int64
			if err := rows.Scan(&g, &tbl, &cnt); err != nil {
				t.Fatalf("scan oracle: %v", err)
			}
			out[tbl] = cnt
		}
		return out
	}

	// 1. Cold count populates cache for owned tables only.
	if got, want := countWithCache(), oracleSingle(); !maps.Equal(got, want) {
		t.Fatalf("cold parity mismatch:\ngot:  %v\nwant: %v", got, want)
	}
	if n := mustQueryInt(t, ctx, database,
		`SELECT count(*) FROM generation_retention_row_count_cache WHERE generation_id = $1 AND table_name = ANY($2::text[])`,
		genID, retentioncache.VolatileTables()); n != 0 {
		t.Fatalf("cache stored %d volatile table rows, want 0", n)
	}

	// 2. Mutate volatile tables directly WITHOUT calling Invalidate.
	execSQL(t, ctx, database, `INSERT INTO activation_obligations (generation_id, scope_id, work_item_id, state, finished_at) VALUES ($1, $2, 'vol-wi-1', 'completed', $3)`, genID, scopeID, now)
	execSQL(t, ctx, database, `INSERT INTO producer_activation_obligations (generation_id, scope_id, work_item_id, state, finished_at) VALUES ($1, $2, 'vol-wi-1', 'completed', $3)`, genID, scopeID, now)
	execSQL(t, ctx, database, `INSERT INTO deployable_unit_reopen_fingerprints (work_item_id, repo_ids, input_fingerprint, logic_version, claimed_at, recorded_at) VALUES ('vol-wi-1', ARRAY['repo-1'], 'fp-1', 1, $1, $1)`, now)
	execSQL(t, ctx, database, `INSERT INTO aws_drift_reopen_fingerprints (work_item_id, scope_id, generation_id, arn_ids, arn_payload_hashes, arn_fingerprint, logic_version, claimed_at, recorded_at) VALUES ('vol-wi-1', $1, $2, ARRAY['arn:1'], ARRAY['h1'], 'afp-1', 1, $3, $3)`, scopeID, genID, now)
	execSQL(t, ctx, database, `INSERT INTO package_manifest_consumption_keys (fact_id, scope_id, generation_id, repository_id, ecosystem, package_name) VALUES ('vol-f-1', $1, $2, 'repo-1', 'npm', 'lodash')`, scopeID, genID)
	execSQL(t, ctx, database, `INSERT INTO package_registry_identity_keys (fact_id, scope_id, generation_id, ecosystem, package_name, package_id) VALUES ('vol-f-1', $1, $2, 'npm', 'lodash', 'pkg:npm/lodash')`, scopeID, genID)
	execSQL(t, ctx, database, `INSERT INTO deferred_maintenance_reopen_owed (domain, scope_id, generation_id, owed_since) VALUES ('deployable_unit_correlation', $1, $2, $3)`, scopeID, genID, now)
	execSQL(t, ctx, database, `INSERT INTO graph_projection_phase_repair_queue (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, enqueued_at, next_attempt_at) VALUES ($1, 'u1', 'r1', $2, 'ks', 'p1', $3, $3, $3)`, scopeID, genID, now)
	execSQL(t, ctx, database, `INSERT INTO fact_replay_events (replay_event_id, work_item_id, scope_id, generation_id, created_at) VALUES ('rep-1', 'vol-wi-1', $1, $2, $3)`, scopeID, genID, now)
	execSQL(t, ctx, database, `INSERT INTO fact_work_item_leases (work_item_id, stage, scope_id, lease_owner, claim_until, last_attempt_at) VALUES ('vol-wi-1', 'reducer', $1, 'owner-1', $2, $2)`, scopeID, now)
	execSQL(t, ctx, database, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at) VALUES ('vol-wi-2', $1, $2, 'reducer', 'other', 'succeeded', $3, $3)`, scopeID, genID, now)

	if got, want := countWithCache(), oracleSingle(); !maps.Equal(got, want) {
		t.Fatalf("after volatile inserts parity mismatch:\ngot:  %v\nwant: %v", got, want)
	}

	// 3. Independently prune volatile tables WITHOUT calling Invalidate.
	execSQL(t, ctx, database, `DELETE FROM activation_obligations WHERE generation_id = $1`, genID)
	execSQL(t, ctx, database, `DELETE FROM producer_activation_obligations WHERE generation_id = $1`, genID)
	execSQL(t, ctx, database, `DELETE FROM deployable_unit_reopen_fingerprints WHERE work_item_id = 'vol-wi-1'`)
	execSQL(t, ctx, database, `DELETE FROM aws_drift_reopen_fingerprints WHERE work_item_id = 'vol-wi-1'`)
	execSQL(t, ctx, database, `DELETE FROM package_manifest_consumption_keys WHERE scope_id = $1`, scopeID)
	execSQL(t, ctx, database, `DELETE FROM package_registry_identity_keys WHERE scope_id = $1`, scopeID)
	execSQL(t, ctx, database, `DELETE FROM deferred_maintenance_reopen_owed WHERE generation_id = $1`, genID)
	execSQL(t, ctx, database, `DELETE FROM graph_projection_phase_repair_queue WHERE generation_id = $1`, genID)
	execSQL(t, ctx, database, `DELETE FROM fact_work_item_leases WHERE work_item_id = 'vol-wi-1'`)

	if got, want := countWithCache(), oracleSingle(); !maps.Equal(got, want) {
		t.Fatalf("after volatile deletes parity mismatch:\ngot:  %v\nwant: %v", got, want)
	}
}

// TestGenerationRetentionRowCountCachePruneAndTriggerContentionLive proves F2
// on live Postgres 18 under -race:
//  1. A slow outer prune transaction that cold-counts [G1, G2] holds zero cache
//     write locks, so concurrent predrain Invalidate (lock_timeout=500ms) and
//     search-index Drain on G2 suffer zero 55P03 rollbacks.
//  2. Concurrent cold-fills on [G2, G3], Invalidate on G2/G3, and reverse-order
//     DELETE FROM scope_generations on [G3, G2] suffer zero 40P01 deadlocks and
//     leave zero orphan cache rows.
func TestGenerationRetentionRowCountCachePruneAndTriggerContentionLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	database.SetMaxOpenConns(16)
	now := time.Now().UTC()

	seedScopeWithGens := func(prefix string, n int) []string {
		scopeID := prefix + "-scope"
		activeGen := prefix + "-act"
		execSQL(t, ctx, database, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now.Add(-15*24*time.Hour))
		execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`, activeGen, scopeID, now.Add(-time.Hour))
		execSQL(t, ctx, database, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGen, scopeID)
		ids := make([]string, 0, n)
		for i := range n {
			genID := fmt.Sprintf("%s-g%02d", prefix, i)
			ts := now.Add(-time.Duration(10-i) * 24 * time.Hour)
			execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at) VALUES ($1, $2, 'snapshot', $3, $3, 'superseded', $3, $4)`, genID, scopeID, ts, ts.Add(time.Hour))
			execSQL(t, ctx, database, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family) VALUES ($1 || '-f', $2, $1, 'repository', 'k', 'git', 'k', $3, $3, '{}'::jsonb, fact_domain_family('repository'))`, genID, scopeID, ts)
			execSQL(t, ctx, database, `INSERT INTO eshu_search_index_documents (scope_id, generation_id, document_id, fact_id, repo_id, source_kind, document, document_length, updated_at) VALUES ($1, $2, 'd1', $2 || '-f', $1, 'file', '{}'::jsonb, 1, $3)`, scopeID, genID, ts)
			execSQL(t, ctx, database, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency) VALUES ($1, $2, 'd1', 't1', 'hello', 1)`, scopeID, genID)
			ids = append(ids, genID)
		}
		return ids
	}

	// Part 1: Outer prune tx cold-counts [G1, G2] and stays open while
	// concurrent predrain Invalidate (500ms lock_timeout) and search-index
	// Drain run against G2.
	pair := seedScopeWithGens("f2-hold", 2)
	g1, g2 := pair[0], pair[1]

	outerTx, err := SQLDB{DB: database}.Begin(ctx)
	if err != nil {
		t.Fatalf("begin outer tx: %v", err)
	}
	defer func() { _ = outerTx.Rollback() }()

	if _, _, _, err := retentioncache.CountRows(ctx, outerTx, SQLDB{DB: database}, generationRetentionRowCountCacheQueries, []string{g1, g2}, now); err != nil {
		t.Fatalf("outer cold CountRows: %v", err)
	}

	// Outer tx is STILL OPEN. Predrain Invalidate with 500ms lock_timeout on G2 must succeed immediately.
	predrainTx, err := SQLDB{DB: database}.Begin(ctx)
	if err != nil {
		t.Fatalf("begin predrain tx: %v", err)
	}
	if _, err := predrainTx.ExecContext(ctx, `SELECT set_config('lock_timeout', '500ms', true)`); err != nil {
		_ = predrainTx.Rollback()
		t.Fatalf("set lock_timeout: %v", err)
	}
	invStart := time.Now()
	if err := retentioncache.Invalidate(ctx, predrainTx, g2); err != nil {
		_ = predrainTx.Rollback()
		t.Fatalf("concurrent predrain Invalidate(G2) failed while outer tx open: %v", err)
	}
	if err := predrainTx.Commit(); err != nil {
		t.Fatalf("commit predrain tx: %v", err)
	}
	if elapsed := time.Since(invStart); elapsed >= 300*time.Millisecond {
		t.Fatalf("concurrent Invalidate(G2) stalled for %s while outer tx open, want immediate", elapsed)
	}

	// Search-index Drain on G2 while outer tx is STILL OPEN must drain without lock yield.
	report, err := indexretention.Drain(ctx, SQLDB{DB: database}, indexretention.Generation{ScopeID: "f2-hold-scope", GenerationID: g2}, &indexretention.Budget{RowCap: 1 << 20})
	if err != nil || !report.Drained() {
		t.Fatalf("concurrent search-index Drain(G2) while outer tx open = %+v, err=%v; want Drained", report, err)
	}
	if err := outerTx.Commit(); err != nil {
		t.Fatalf("commit outer tx: %v", err)
	}

	// Part 2: Race concurrent CountRows fills on [G2, G3], Invalidate, and
	// reverse-ordered DELETE FROM scope_generations on [G3, G2] across rounds.
	var lockTimeouts, deadlocks atomic.Int64
	for round := range 8 {
		gens := seedScopeWithGens(fmt.Sprintf("f2-race-%02d", round), 3)
		forward := []string{gens[1], gens[2]}
		reverse := []string{gens[2], gens[1]}

		var wg sync.WaitGroup
		start := make(chan struct{})
		errCh := make(chan error, 16)

		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for range 4 {
					tx, err := SQLDB{DB: database}.Begin(ctx)
					if err != nil {
						errCh <- err
						return
					}
					_, _, _, err = retentioncache.CountRows(ctx, tx, SQLDB{DB: database}, generationRetentionRowCountCacheQueries, forward, now)
					_ = tx.Commit()
					if err != nil {
						recordPGCode(err, &lockTimeouts, &deadlocks)
						errCh <- fmt.Errorf("CountRows: %w", err)
						return
					}
				}
			}()
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for _, id := range reverse {
				tx, err := SQLDB{DB: database}.Begin(ctx)
				if err != nil {
					errCh <- err
					return
				}
				_, _ = tx.ExecContext(ctx, `SELECT set_config('lock_timeout', '500ms', true)`)
				if err := retentioncache.Invalidate(ctx, tx, id); err != nil {
					_ = tx.Rollback()
					recordPGCode(err, &lockTimeouts, &deadlocks)
					// 55P03 lock timeout while racing a real DELETE FROM
					// scope_generations on the same generation is the intended
					// F9 lock-yield rollback (callers check isLockYield /
					// IsLockNotAvailable and never commit an uninvalidated delete).
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
						continue
					}
					errCh <- fmt.Errorf("Invalidate(%s): %w", id, err)
					return
				}
				if err := tx.Commit(); err != nil {
					errCh <- err
					return
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := database.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = ANY($1::text[])`, reverse); err != nil {
				recordPGCode(err, &lockTimeouts, &deadlocks)
				errCh <- fmt.Errorf("DELETE scope_generations(%v): %w", reverse, err)
			}
		}()

		close(start)
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatal(e)
		}
	}
	if deadlocks.Load() != 0 {
		t.Fatalf("contention deadlocks: 40P01=%d (55P03 yields=%d), want 0 deadlocks", deadlocks.Load(), lockTimeouts.Load())
	}
	if orphans := mustQueryInt(t, ctx, database, `SELECT count(*) FROM generation_retention_row_count_cache AS c WHERE NOT EXISTS (SELECT 1 FROM scope_generations AS g WHERE g.generation_id = c.generation_id)`); orphans != 0 {
		t.Fatalf("generation_retention_row_count_cache retained %d orphan rows after concurrent delete/fill race, want 0", orphans)
	}
}

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func recordPGCode(err error, lockTimeouts, deadlocks *atomic.Int64) {
	if isPGCode(err, "55P03") {
		lockTimeouts.Add(1)
	}
	if isPGCode(err, "40P01") {
		deadlocks.Add(1)
	}
}
