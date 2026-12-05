// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestIdentityEpochRepeatableReadSnapshotPreventsTearingAndUnstableRetriesLive
// proves #12035 on live PostgreSQL 18: under simultaneous aperiodic multi-scope
// generation commits spanning multiple 500-row keyset pages, both cached and
// uncached ListActiveContainerImageIdentityFacts runs execute inside one
// REPEATABLE READ READ ONLY snapshot, producing zero intra-load page tearing,
// zero identity_epoch_unstable errors, and no query-plan regression under
// REPEATABLE READ.
func TestIdentityEpochRepeatableReadSnapshotPreventsTearingAndUnstableRetriesLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
	sqlDB.SetMaxOpenConns(16)

	const (
		scopeCount    = 20
		factsPerScope = 60 // 1,200 active identity rows = 3 keyset pages (500/page)
		totalWant     = scopeCount * factsPerScope
	)
	baseTime := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)

	seedScopeGen := func(tx *sql.Tx, scopeIdx, genNum int) error {
		scopeID := fmt.Sprintf("scope-rr-%02d", scopeIdx)
		genID := fmt.Sprintf("gen-rr-%02d-%04d", scopeIdx, genNum)
		if genNum == 0 {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
				 VALUES ($1, 'repository', 'oci_registry', $1, 'oci_registry', $1, $2, $2, 'active', $3)`,
				scopeID, baseTime, genID); err != nil {
				return err
			}
		} else {
			prevGen := fmt.Sprintf("gen-rr-%02d-%04d", scopeIdx, genNum-1)
			if _, err := tx.ExecContext(ctx,
				`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`,
				scopeID, prevGen); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			 VALUES ($1, $2, 'scheduled', $3, now(), 'active', now())`,
			genID, scopeID, baseTime); err != nil {
			return err
		}
		if genNum > 0 {
			if _, err := tx.ExecContext(ctx,
				`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
				scopeID, genID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			 SELECT $1 || '-' || lpad(i::text, 3, '0'), $2, $1, 'oci_registry.image_tag_observation', 'sk-' || $2 || '-' || i,
			        'oci_registry', 'src-' || $2 || '-' || i, $3::timestamptz + ((i * 100 + $4) * interval '1 millisecond'), now(), FALSE,
			        '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb
			 FROM generate_series(0, $5 - 1) AS i`,
			genID, scopeID, baseTime, scopeIdx, factsPerScope)
		return err
	}

	initTx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin initial seed: %v", err)
	}
	for s := range scopeCount {
		if err := seedScopeGen(initTx, s, 0); err != nil {
			_ = initTx.Rollback()
			t.Fatalf("seed scope %d: %v", s, err)
		}
	}
	if err := initTx.Commit(); err != nil {
		t.Fatalf("commit initial seed: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	cache, err := NewIdentityEpochCache(testInstruments(), 0, WithHeartbeatInterval(30*time.Second))
	if err != nil {
		t.Fatalf("NewIdentityEpochCache: %v", err)
	}
	cachedStore := NewFactStoreWithIdentityCache(SQLDB{DB: sqlDB}, cache)
	uncachedStore := NewFactStore(SQLDB{DB: sqlDB})

	stopWriter := make(chan struct{})
	var writerCommits atomic.Int64
	var writerErr atomic.Value
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		gens := make([]int, scopeCount)
		for step := 0; ; step++ {
			select {
			case <-stopWriter:
				return
			default:
			}
			scopeIdx := (step * 7) % scopeCount
			gens[scopeIdx]++
			tx, txErr := sqlDB.BeginTx(ctx, nil)
			if txErr != nil {
				writerErr.Store(txErr)
				return
			}
			if flipErr := seedScopeGen(tx, scopeIdx, gens[scopeIdx]); flipErr != nil {
				_ = tx.Rollback()
				writerErr.Store(flipErr)
				return
			}
			if commitErr := tx.Commit(); commitErr != nil {
				writerErr.Store(commitErr)
				return
			}
			writerCommits.Add(1)
			time.Sleep(time.Duration(1+(step%4)) * time.Millisecond)
		}
	}()

	var readerWG sync.WaitGroup
	var totalReads atomic.Int64
	errCh := make(chan error, 64)
	deadline := time.Now().Add(15 * time.Second)
	for r := range 4 {
		readerWG.Add(1)
		go func(id int) {
			defer readerWG.Done()
			store := cachedStore
			if id%2 == 1 {
				store = uncachedStore
			}
			for iter := 0; iter < 8 || (writerCommits.Load() < 15 && time.Now().Before(deadline)); iter++ {
				if time.Now().After(deadline) {
					break
				}
				rows, loadErr := store.ListActiveContainerImageIdentityFacts(ctx)
				if loadErr != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, iter, loadErr)
					return
				}
				if tearErr := assertUntornIdentitySnapshot(rows, scopeCount, factsPerScope, totalWant); tearErr != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, iter, tearErr)
					return
				}
				totalReads.Add(1)
			}
		}(r)
	}
	readerWG.Wait()
	close(stopWriter)
	writerWG.Wait()
	close(errCh)

	if wErr := writerErr.Load(); wErr != nil {
		t.Fatalf("background generation writer failed: %v", wErr)
	}
	for rErr := range errCh {
		t.Fatalf("concurrent identity read failed: %v", rErr)
	}
	if commits := writerCommits.Load(); commits < 10 {
		t.Fatalf("writer commits = %d, want >= 10 concurrent flips during reads", commits)
	}
	t.Logf("live RR snapshot concurrency proof: commits=%d untorn_reads=%d", writerCommits.Load(), totalReads.Load())
}

func assertUntornIdentitySnapshot(rows []facts.Envelope, scopeCount, factsPerScope, totalWant int) error {
	if len(rows) != totalWant {
		return fmt.Errorf("torn total row count = %d, want %d", len(rows), totalWant)
	}
	perScopeGen := make(map[string]string, scopeCount)
	perScopeCount := make(map[string]int, scopeCount)
	for _, env := range rows {
		if prev, ok := perScopeGen[env.ScopeID]; ok && prev != env.GenerationID {
			return fmt.Errorf("torn scope %s: mixed generations %q and %q in one load", env.ScopeID, prev, env.GenerationID)
		}
		perScopeGen[env.ScopeID] = env.GenerationID
		perScopeCount[env.ScopeID]++
	}
	for s := range scopeCount {
		scopeID := fmt.Sprintf("scope-rr-%02d", s)
		if perScopeCount[scopeID] != factsPerScope {
			return fmt.Errorf("torn scope %s: got %d rows, want %d", scopeID, perScopeCount[scopeID], factsPerScope)
		}
	}
	return nil
}

// TestIdentityPageQueryPlanUnderRepeatableReadLive proves that executing
// listActiveContainerImageIdentityFactsQuery inside a REPEATABLE READ READ ONLY
// transaction (#12035) preserves the ordered Index Scan on
// fact_records_identity_epoch_idx_v2 with a hashed SubPlan active-generation
// filter and keyset Index Cond on a mid-load page (no Sort, no Seq Scan).
func TestIdentityPageQueryPlanUnderRepeatableReadLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
	exec := func(q string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %.80q: %v", q, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
	      SELECT 'scope-'||n, 'src', 'oci_registry', 'key-'||n, 'col', 'p'||n, now(), now(), 'active', 'gen-'||n||'-a' FROM generate_series(1,150) n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	      SELECT 'gen-'||n||'-'||g, 'scope-'||n, 'sched', now(), now(), CASE g WHEN 'a' THEN 'active' ELSE 'superseded' END
	      FROM generate_series(1,150) n, (VALUES ('a'),('s')) gs(g)`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
	      SELECT 'f-'||n||'-'||g||'-'||i, 'scope-'||n, 'gen-'||n||'-'||g, 'oci_registry.image_tag_observation',
	             'k'||n||'-'||g||'-'||i, 'oci_registry', 'sk'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb
	      FROM generate_series(1,150) n, (VALUES ('a',500),('s',400)) gs(g,cnt), LATERAL generate_series(1,gs.cnt) i`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
	      SELECT 'b-'||n||'-'||i, 'scope-'||n, 'gen-'||n||'-a', 'file', 'b'||n||'-'||i, 'git', 'bk'||i, now(), now(), '{}'::jsonb
	      FROM generate_series(1,150) n, generate_series(1,800) i`)
	exec(`ANALYZE ingestion_scopes, scope_generations, fact_records`)

	var cursorObservedAt time.Time
	var cursorFactID string
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT observed_at, fact_id FROM fact_records
		  WHERE fact_kind = 'oci_registry.image_tag_observation' AND generation_id LIKE '%-a'
		  ORDER BY observed_at, fact_id OFFSET 30000 LIMIT 1`).Scan(&cursorObservedAt, &cursorFactID); err != nil {
		t.Fatalf("pick mid-load cursor: %v", err)
	}

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin repeatable-read explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, tc := range []struct {
		name       string
		cursor     any
		factID     string
		wantKeyset bool
	}{
		{name: "first page (REPEATABLE READ)", cursor: nil, factID: "", wantKeyset: false},
		{name: "mid-load page (REPEATABLE READ)", cursor: cursorObservedAt.UTC(), factID: cursorFactID, wantKeyset: true},
	} {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+listActiveContainerImageIdentityFactsQuery,
			tc.cursor, tc.factID, listFactsByKindPageSize).Scan(&raw); err != nil {
			t.Fatalf("explain %s: %v", tc.name, err)
		}
		assertIdentityPageShape(t, tc.name, tc.wantKeyset, decodeIdentityPagePlan(t, raw))
	}
}
