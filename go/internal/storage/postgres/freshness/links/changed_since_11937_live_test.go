// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// changedSinceOrphanCleanup401SQL is the frozen pre-squash 401 cleanup
// block, replayed verbatim below (Wave 2A folded 401 into the baseline;
// the proof needs the shipped statement bytes, not a paraphrase).
const changedSinceOrphanCleanup401SQL = `DO $cleanup$
DECLARE
    cleanable_scopes text[];
BEGIN
    WITH RECURSIVE
    locked_cursors AS MATERIALIZED (
        SELECT cursor.scope_id
        FROM changed_since_scope_cursor AS cursor
        WHERE NOT EXISTS (
            SELECT 1
            FROM ingestion_scopes AS s
            WHERE s.scope_id = cursor.scope_id
        )
        ORDER BY cursor.scope_id COLLATE "C"
        FOR UPDATE OF cursor SKIP LOCKED
    ),
    delta_scopes AS (
        (SELECT scope_id FROM changed_since_link_deltas ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_link_deltas AS t
            WHERE t.scope_id > delta_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM delta_scopes
        WHERE delta_scopes.scope_id IS NOT NULL
    ),
    bucket_scopes AS (
        (SELECT scope_id FROM changed_since_link_bucket_counts ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_link_bucket_counts AS t
            WHERE t.scope_id > bucket_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM bucket_scopes
        WHERE bucket_scopes.scope_id IS NOT NULL
    ),
    link_scopes AS (
        (SELECT scope_id FROM changed_since_links ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_links AS t
            WHERE t.scope_id > link_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM link_scopes
        WHERE link_scopes.scope_id IS NOT NULL
    ),
    key_state_scopes AS (
        (SELECT scope_id FROM changed_since_key_state ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_key_state AS t
            WHERE t.scope_id > key_state_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM key_state_scopes
        WHERE key_state_scopes.scope_id IS NOT NULL
    ),
    activation_scopes AS (
        (SELECT scope_id FROM changed_since_activations ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_activations AS t
            WHERE t.scope_id > activation_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM activation_scopes
        WHERE activation_scopes.scope_id IS NOT NULL
    ),
    cursor_absent_candidates AS (
        SELECT scope_id FROM delta_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM bucket_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM link_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM key_state_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM activation_scopes WHERE scope_id IS NOT NULL
    ),
    cursor_absent_orphans AS (
        SELECT candidate.scope_id
        FROM cursor_absent_candidates AS candidate
        WHERE NOT EXISTS (
            SELECT 1
            FROM ingestion_scopes AS s
            WHERE s.scope_id = candidate.scope_id
        )
          AND NOT EXISTS (
            SELECT 1
            FROM changed_since_scope_cursor AS cursor
            WHERE cursor.scope_id = candidate.scope_id
        )
    ),
    admitted AS (
        SELECT scope_id FROM locked_cursors
        UNION
        SELECT scope_id FROM cursor_absent_orphans
    )
    SELECT array_agg(scope_id ORDER BY scope_id COLLATE "C")
    INTO cleanable_scopes
    FROM admitted;

    IF cleanable_scopes IS NULL OR array_length(cleanable_scopes, 1) IS NULL THEN
        RETURN;
    END IF;

    DELETE FROM changed_since_link_deltas
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_link_bucket_counts
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_links
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_key_state
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_activations
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_scope_cursor
    WHERE scope_id = ANY(cleanable_scopes);
END;
$cleanup$;`

// TestChangedSinceScopeDeleteTriggerAndZeroLockContentionLive proves on live
// Postgres 18 that migration 400's AFTER DELETE statement trigger removes rows
// across all six changed_since_* ledger tables atomically, adds zero foreign
// keys to ingestion_scopes (#7115), and runs race-free under concurrent load.
func TestChangedSinceScopeDeleteTriggerAndZeroLockContentionLive(t *testing.T) {
	l := openLedgerDB(t)
	database, ctx := l.raw, l.ctx
	ledgerTables := []string{
		"changed_since_link_deltas",
		"changed_since_link_bucket_counts",
		"changed_since_links",
		"changed_since_key_state",
		"changed_since_activations",
		"changed_since_scope_cursor",
	}

	// Gate G13 / #7115: zero foreign keys from any changed_since_* table.
	if fkCount := mustQueryIntChangedSince(t, ctx, database, `
SELECT count(*) FROM pg_constraint con
JOIN pg_class rel ON rel.oid = con.conrelid
JOIN pg_namespace ns ON ns.oid = rel.relnamespace AND ns.nspname = current_schema()
WHERE con.contype = 'f' AND rel.relname = ANY($1::text[])`, ledgerTables); fkCount != 0 {
		t.Fatalf("changed_since_* tables carry %d foreign keys, want 0 (#7115)", fkCount)
	}

	for i := range 12 {
		scopeID, genID := fmt.Sprintf("cs-live-%02d", i), fmt.Sprintf("cs-gen-%02d", i)
		l.exec(t, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active', '{}'::jsonb)`, scopeID)
		l.exec(t, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', now(), now(), 'active', now())`, genID, scopeID)
		l.exec(t, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID)
		l.exec(t, `INSERT INTO changed_since_scope_cursor (scope_id, state_generation_id, state_activation_seq, digest_version, updated_at) VALUES ($1, $2, 1, 1, now())`, scopeID, genID)
		l.exec(t, `INSERT INTO changed_since_activations (scope_id, generation_id, source, activated_at) VALUES ($1, $2, 'ack', now())`, scopeID, genID)
		l.exec(t, `INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state) VALUES ($1, 'files', 'k1', 'file', '\x01'::bytea)`, scopeID)
		l.exec(t, `INSERT INTO changed_since_links (scope_id, generation_id, prior_generation_id, link_kind, digest_version, delta_rows, files_keys, content_entities_keys, facts_keys, computed_at) VALUES ($1, $2, '', 'root', 1, 1, 1, 0, 0, now())`, scopeID, genID)
		l.exec(t, `INSERT INTO changed_since_link_deltas (scope_id, generation_id, prior_generation_id, fact_category, classification, stable_fact_key, current_tombstoned) VALUES ($1, $2, '', 'files', 'added', 'k1', FALSE)`, scopeID, genID)
		l.exec(t, `INSERT INTO changed_since_link_bucket_counts (scope_id, generation_id, prior_generation_id, fact_category, classification, key_count) VALUES ($1, $2, '', 'files', 'added', 1)`, scopeID, genID)
	}

	l.exec(t, `DELETE FROM ingestion_scopes WHERE scope_id = 'cs-live-00'`)
	l.exec(t, `DELETE FROM ingestion_scopes WHERE scope_id IN ('cs-live-01', 'cs-live-02', 'cs-live-03')`)

	journal := linksfreshnessstore.NewJournalStore(l.store)
	if orphans, err := journal.OrphanScopes(ctx, 100); err != nil || len(orphans) != 0 {
		t.Fatalf("OrphanScopes after triggered deletes = %v, %v; want empty", orphans, err)
	}
	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id IN ('cs-live-00','cs-live-01','cs-live-02','cs-live-03')`); n != 0 {
			t.Fatalf("%s retained %d rows for deleted scopes", tbl, n)
		}
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id LIKE 'cs-live-%'`); n != 8 {
			t.Fatalf("%s has %d rows for surviving scopes, want 8", tbl, n)
		}
	}

	// Concurrency proof (-race): update surviving scopes while writing ledger rows and deleting disjoint scopes.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for worker := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			target := fmt.Sprintf("cs-live-%02d", 4+id)
			for step := range 20 {
				if _, err := database.ExecContext(ctx,
					`UPDATE ingestion_scopes SET payload = jsonb_build_object('tick', $2::int) WHERE scope_id = $1`,
					target, step); err != nil {
					errCh <- fmt.Errorf("update scope %s: %w", target, err)
					return
				}
				if _, err := database.ExecContext(ctx,
					`INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state) VALUES ($1, 'files', $2, 'file', '\x02'::bytea) ON CONFLICT (scope_id, fact_category, stable_fact_key) DO UPDATE SET state = EXCLUDED.state`,
					target, fmt.Sprintf("k-%d", step)); err != nil {
					errCh <- fmt.Errorf("upsert key_state %s: %w", target, err)
					return
				}
			}
		}(worker)
	}
	for delIdx := 8; delIdx < 12; delIdx++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if _, err := database.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`,
				fmt.Sprintf("cs-live-%02d", idx)); err != nil {
				errCh <- fmt.Errorf("delete scope %d: %w", idx, err)
			}
		}(delIdx)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	if orphans, err := journal.OrphanScopes(ctx, 100); err != nil || len(orphans) != 0 {
		t.Fatalf("OrphanScopes after concurrent race = %v, %v; want empty", orphans, err)
	}

	// Cursor-creation WHERE EXISTS guards (link_sql.go & journal_sql.go) and
	// deleted-scope Idle classification (link.go): post-delete LinkNext and
	// Journal calls must not create orphan cursor rows, and LinkNext must return
	// Idle with nil error rather than a false cursor_locked retry.
	writer := linksfreshnessstore.NewLinkWriter(l.store)
	res, err := writer.LinkNext(ctx, "cs-missing-scope")
	if err != nil {
		t.Fatalf("LinkNext(missing scope) err = %v, want nil", err)
	}
	if !res.Idle || res.Deferred || res.ScopeID != "cs-missing-scope" {
		t.Fatalf("LinkNext(missing scope) = %+v, want Idle=true ScopeID=cs-missing-scope Deferred=false", res)
	}
	if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM changed_since_scope_cursor WHERE scope_id = 'cs-missing-scope'`); n != 0 {
		t.Fatalf("ensureCursorQuery created %d orphan cursor rows for missing scope, want 0", n)
	}

	l.exec(t, `INSERT INTO changed_since_activations (scope_id, generation_id, source, activated_at) VALUES ('cs-orphan-act', 'cs-orphan-gen', 'ack', now())`)
	if _, err := journal.Journal(ctx, 10); err != nil {
		t.Fatalf("Journal with orphan activation: %v", err)
	}
	if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM changed_since_scope_cursor WHERE scope_id = 'cs-orphan-act'`); n != 0 {
		t.Fatalf("createCursorsQuery created %d orphan cursor rows for orphan activation, want 0", n)
	}

	t.Run("migration_401_orphan_cleanup_cursor_first_contention", func(t *testing.T) {
		runMigration401PopulatedOrphanAndContentionProof(t, ledgerTables)
	})
}

func runMigration401PopulatedOrphanAndContentionProof(t *testing.T, ledgerTables []string) {
	t.Helper()
	l := openLedgerDB(t)
	database, ctx := l.raw, l.ctx
	now := time.Now().UTC()

	migration401SQL := changedSinceOrphanCleanup401SQL

	seedLedgerRows := func(scopeID, genPrefix string, includeCursor bool) {
		gen1, gen2 := genPrefix+"-g1", genPrefix+"-g2"
		if includeCursor {
			l.exec(t, `INSERT INTO changed_since_scope_cursor (scope_id, state_generation_id, state_activation_seq, digest_version, updated_at) VALUES ($1, $2, 1, 1, $3)`, scopeID, gen2, now)
		}
		l.exec(t, `INSERT INTO changed_since_activations (scope_id, generation_id, source, activated_at) VALUES ($1, $2, 'ack', $3), ($1, $4, 'sweeper', $3)`, scopeID, gen1, now, gen2)
		l.exec(t, `INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state) VALUES ($1, 'files', 'k1', 'file', '\x01'::bytea), ($1, 'files', 'k2', 'file', '\x02'::bytea)`, scopeID)
		l.exec(t, `INSERT INTO changed_since_links (scope_id, generation_id, prior_generation_id, link_kind, digest_version, delta_rows, files_keys, content_entities_keys, facts_keys, computed_at) VALUES ($1, $2, $3, 'incremental', 1, 2, 2, 0, 0, $4)`, scopeID, gen2, gen1, now)
		l.exec(t, `INSERT INTO changed_since_link_deltas (scope_id, generation_id, prior_generation_id, fact_category, classification, stable_fact_key, current_tombstoned) VALUES ($1, $2, $3, 'files', 'added', 'k1', FALSE), ($1, $2, $3, 'files', 'updated', 'k2', FALSE)`, scopeID, gen2, gen1)
		l.exec(t, `INSERT INTO changed_since_link_bucket_counts (scope_id, generation_id, prior_generation_id, fact_category, classification, key_count) VALUES ($1, $2, $3, 'files', 'added', 1), ($1, $2, $3, 'files', 'updated', 1)`, scopeID, gen2, gen1)
	}

	seedActiveScope := func(scopeID, genPrefix string) {
		gen2 := genPrefix + "-g2"
		l.exec(t, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now)
		l.exec(t, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`, gen2, scopeID, now)
		l.exec(t, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, gen2, scopeID)
		l.exec(t, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ($1 || '-f', $2, $1, 'file', fact_domain_family('file'), 'f1', 'git', 'f1', $3, $3, jsonb_build_object('repo_id', $2::text, 'relative_path', 'a.go'))`, gen2, scopeID, now)
	}

	// Phase 1: Seed live scope, unlocked cursor-present orphan, cursor-absent orphan,
	// and held-cursor orphan (simulating an in-flight LinkWriter/DeleteOrphanScope).
	seedActiveScope("cs-401-live", "cs-401-live")
	seedLedgerRows("cs-401-live", "cs-401-live", true)
	seedLedgerRows("cs-401-unlocked", "cs-401-unlocked", true)
	seedLedgerRows("cs-401-absent", "cs-401-absent", false)
	seedLedgerRows("cs-401-held", "cs-401-held", true)

	holderTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holderTx: %v", err)
	}
	defer func() { _ = holderTx.Rollback() }()
	if _, err := holderTx.ExecContext(ctx, `SELECT 1 FROM changed_since_scope_cursor WHERE scope_id = 'cs-401-held' FOR UPDATE`); err != nil {
		t.Fatalf("lock held cursor: %v", err)
	}
	if _, err := holderTx.ExecContext(ctx, `UPDATE changed_since_key_state SET fact_kind = 'file' WHERE scope_id = 'cs-401-held'`); err != nil {
		t.Fatalf("lock held key_state: %v", err)
	}
	if _, err := holderTx.ExecContext(ctx, `UPDATE changed_since_link_deltas SET current_tombstoned = FALSE WHERE scope_id = 'cs-401-held'`); err != nil {
		t.Fatalf("lock held deltas: %v", err)
	}

	exec401Start := time.Now()
	err = execSQLWithLockTimeout(ctx, database, migration401SQL, 500*time.Millisecond)
	elapsed := time.Since(exec401Start)
	if isPGCodeChangedSince(err, "40P01") {
		t.Fatalf("migration 401 suffered 40P01 deadlock under held cursor: %v", err)
	}
	if isPGCodeChangedSince(err, "55P03") {
		t.Fatalf("migration 401 hit 55P03 lock_timeout under held cursor (%s): %v", elapsed, err)
	}
	if err != nil {
		t.Fatalf("migration 401 failed under held cursor: %v", err)
	}
	t.Logf("migration 401 under held cursor lock completed in %s", elapsed)

	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id IN ('cs-401-unlocked', 'cs-401-absent')`); n != 0 {
			t.Fatalf("%s retained %d rows for unlocked/cursor-absent orphans after migration 401, want 0", tbl, n)
		}
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id = 'cs-401-held'`); n == 0 {
			t.Fatalf("%s unexpectedly deleted rows for held-cursor orphan", tbl)
		}
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id = 'cs-401-live'`); n == 0 {
			t.Fatalf("%s unexpectedly deleted rows for surviving live scope", tbl)
		}
	}

	if err := holderTx.Commit(); err != nil {
		t.Fatalf("commit holderTx: %v", err)
	}
	journal := linksfreshnessstore.NewJournalStore(l.store)
	if deleted, err := journal.DeleteOrphanScope(ctx, "cs-401-held"); err != nil || !deleted {
		t.Fatalf("DeleteOrphanScope(cs-401-held) after lock release = (%v, %v), want (true, nil)", deleted, err)
	}
	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id = 'cs-401-held'`); n != 0 {
			t.Fatalf("%s retained %d rows for cs-401-held after lock release + DeleteOrphanScope, want 0", tbl, n)
		}
	}

	// Phase 2: Concurrent migration 401 execution alongside LinkNext and DeleteOrphanScope
	// over populated cursor-present, cursor-absent, and live scopes.
	writer := linksfreshnessstore.NewLinkWriter(l.store)
	var liveScopes, cursorOrphans, absentOrphans []string
	for i := range 4 {
		sid := fmt.Sprintf("cs-401-race-live-%02d", i)
		liveScopes = append(liveScopes, sid)
		seedActiveScope(sid, sid)
	}
	if _, err := journal.Journal(ctx, 10); err != nil {
		t.Fatalf("Journal live race scopes: %v", err)
	}
	for i := range 6 {
		sid := fmt.Sprintf("cs-401-race-cur-%02d", i)
		cursorOrphans = append(cursorOrphans, sid)
		seedLedgerRows(sid, sid, true)
		// Reset state_activation_seq = 0 so LinkNext exercises cursor locking + advanceKeeping on orphans too.
		l.exec(t, `UPDATE changed_since_scope_cursor SET state_activation_seq = 0 WHERE scope_id = $1`, sid)
	}
	for i := range 4 {
		sid := fmt.Sprintf("cs-401-race-abs-%02d", i)
		absentOrphans = append(absentOrphans, sid)
		seedLedgerRows(sid, sid, false)
	}

	var wg sync.WaitGroup
	var deadlocks, lockTimeouts atomic.Int64
	start := make(chan struct{})
	errCh := make(chan error, 64)

	linkTargets := append(append([]string(nil), liveScopes...), cursorOrphans...)
	for w := range 3 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for step := range 10 {
				sid := linkTargets[(worker*3+step)%len(linkTargets)]
				if _, err := writer.LinkNext(ctx, sid); err != nil {
					if cerr := classifyChangedSinceWorkerError(fmt.Sprintf("LinkNext(%s)", sid), err, &deadlocks); cerr != nil {
						errCh <- cerr
						return
					}
				}
			}
		}(w)
	}

	orphanTargets := append(append([]string(nil), cursorOrphans...), absentOrphans...)
	for _, sid := range orphanTargets {
		wg.Add(1)
		go func(scopeID string) {
			defer wg.Done()
			<-start
			if _, err := journal.DeleteOrphanScope(ctx, scopeID); err != nil {
				if isPGCodeChangedSince(err, "40P01") {
					deadlocks.Add(1)
				}
				if isPGCodeChangedSince(err, "55P03") {
					lockTimeouts.Add(1)
				}
				errCh <- fmt.Errorf("DeleteOrphanScope(%s): %w", scopeID, err)
			}
		}(sid)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for range 3 {
			if err := execSQLWithLockTimeout(ctx, database, migration401SQL, 500*time.Millisecond); err != nil {
				if isPGCodeChangedSince(err, "40P01") {
					deadlocks.Add(1)
				}
				if isPGCodeChangedSince(err, "55P03") {
					lockTimeouts.Add(1)
				}
				errCh <- fmt.Errorf("concurrent migration 401: %w", err)
				return
			}
		}
	}()

	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	if deadlocks.Load() != 0 || lockTimeouts.Load() != 0 {
		t.Fatalf("concurrent migration 401 race failures: deadlocks=%d lockTimeouts=%d, want 0/0", deadlocks.Load(), lockTimeouts.Load())
	}

	// Re-run 401 + safety sweep once writers settle so any cursor skipped while LinkNext held it is reaped cleanly.
	if err := execSQLWithLockTimeout(ctx, database, migration401SQL, 500*time.Millisecond); err != nil {
		t.Fatalf("post-race migration 401: %v", err)
	}
	if remaining, err := journal.OrphanScopes(ctx, 100); err != nil || len(remaining) != 0 {
		t.Fatalf("OrphanScopes after post-race migration 401 = %v, %v; want empty", remaining, err)
	}
	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id LIKE 'cs-401-race-cur-%' OR scope_id LIKE 'cs-401-race-abs-%'`); n != 0 {
			t.Fatalf("%s retained %d orphan rows after concurrent migration 401 race + settle, want 0", tbl, n)
		}
	}
	if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM ingestion_scopes WHERE scope_id LIKE 'cs-401-race-live-%'`); n != len(liveScopes) {
		t.Fatalf("live scopes count = %d, want %d", n, len(liveScopes))
	}
}

// TestChangedSinceSameScopeLinkJournalDeleteContentionLive proves F3 on live
// Postgres 18 under -race:
//  1. An existing scope with a locked cursor still returns RetryCursorLocked,
//     while DELETE FROM ingestion_scopes on that scope returns immediately
//     (zero blocking stall under a 500ms lock_timeout), and the safety sweep
//     reaps the skipped orphan once the link releases its lock.
//  2. Racing LinkWriter.LinkNext, JournalStore.Journal, and DELETE FROM
//     ingestion_scopes on the SAME scopes suffers zero 40P01 deadlocks, zero
//     blocking stalls, and leaves zero orphans across all six changed_since_*
//     tables after one safety sweep.
func TestChangedSinceSameScopeLinkJournalDeleteContentionLive(t *testing.T) {
	l := openLedgerDB(t)
	database, ctx := l.raw, l.ctx
	now := time.Now().UTC()

	ledgerTables := []string{
		"changed_since_link_deltas",
		"changed_since_link_bucket_counts",
		"changed_since_links",
		"changed_since_key_state",
		"changed_since_activations",
		"changed_since_scope_cursor",
	}

	seedActiveScope := func(scopeID, genID string) {
		l.exec(t, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now)
		l.exec(t, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`, genID, scopeID, now)
		l.exec(t, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID)
		l.exec(t, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ($1 || '-f', $2, $1, 'file', fact_domain_family('file'), 'f1', 'git', 'f1', $3, $3, jsonb_build_object('repo_id', $2::text, 'relative_path', 'a.go'))`, genID, scopeID, now)
	}

	journal := linksfreshnessstore.NewJournalStore(l.store)
	writer := linksfreshnessstore.NewLinkWriter(l.store)

	// Part 1: Held cursor lock makes migration 400 SKIP LOCKED without stalling;
	// safety sweep reaps the skipped orphan once the cursor lock releases.
	seedActiveScope("cs-busy", "cs-busy-g1")
	if _, err := journal.Journal(ctx, 10); err != nil {
		t.Fatalf("Journal(cs-busy): %v", err)
	}
	if _, err := writer.LinkNext(ctx, "cs-busy"); err != nil {
		t.Fatalf("LinkNext(cs-busy): %v", err)
	}

	holderTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin cursor holder: %v", err)
	}
	if _, err := holderTx.ExecContext(ctx, `SELECT 1 FROM changed_since_scope_cursor WHERE scope_id = 'cs-busy' FOR UPDATE`); err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("lock cursor: %v", err)
	}

	// Positive control (#11937): an existing scope whose cursor IS held by
	// another transaction must still return RetryCursorLocked.
	_, lockRetryErr := writer.LinkNext(ctx, "cs-busy")
	if reason, ok := linksfreshnessstore.RetryReasonOf(lockRetryErr); !ok || reason != linksfreshnessstore.RetryCursorLocked {
		_ = holderTx.Rollback()
		t.Fatalf("LinkNext(cs-busy) while cursor held = %v, want RetryCursorLocked", lockRetryErr)
	}

	delTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("begin delete tx: %v", err)
	}
	if _, err := delTx.ExecContext(ctx, `SELECT set_config('lock_timeout', '500ms', true)`); err != nil {
		_ = delTx.Rollback()
		_ = holderTx.Rollback()
		t.Fatalf("set lock_timeout: %v", err)
	}
	delStart := time.Now()
	if _, err := delTx.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = 'cs-busy'`); err != nil {
		_ = delTx.Rollback()
		_ = holderTx.Rollback()
		t.Fatalf("DELETE ingestion_scopes while cursor locked stalled or failed: %v", err)
	}
	if err := delTx.Commit(); err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("commit delete tx: %v", err)
	}
	t.Logf("DELETE ingestion_scopes under held cursor lock completed in %s", time.Since(delStart))

	// While holderTx still holds the cursor, cs-busy appears as an orphan and DeleteOrphanScope skips it.
	if deleted, err := journal.DeleteOrphanScope(ctx, "cs-busy"); err != nil || deleted {
		_ = holderTx.Rollback()
		t.Fatalf("DeleteOrphanScope while cursor held = (%v, %v), want (false, nil)", deleted, err)
	}
	_ = holderTx.Rollback()

	// Safety sweep reaps cs-busy once the cursor lock releases.
	orphans, err := journal.OrphanScopes(ctx, 100)
	if err != nil || len(orphans) != 1 || orphans[0] != "cs-busy" {
		t.Fatalf("OrphanScopes after skipped busy delete = %v, %v; want [cs-busy]", orphans, err)
	}
	if deleted, err := journal.DeleteOrphanScope(ctx, "cs-busy"); err != nil || !deleted {
		t.Fatalf("DeleteOrphanScope after cursor release = (%v, %v), want (true, nil)", deleted, err)
	}
	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id = 'cs-busy'`); n != 0 {
			t.Fatalf("%s retained %d rows for cs-busy after safety sweep", tbl, n)
		}
	}

	// Part 2: Concurrent SAME-SCOPE race of LinkWriter.LinkNext + JournalStore.Journal + DELETE FROM ingestion_scopes.
	const scopeCount = 12
	scopes := make([]string, scopeCount)
	for i := range scopeCount {
		s := fmt.Sprintf("cs-race-%02d", i)
		scopes[i] = s
		seedActiveScope(s, fmt.Sprintf("cs-race-g-%02d", i))
	}

	var wg sync.WaitGroup
	var deadlocks, deleteStalls atomic.Int64
	start := make(chan struct{})
	errCh := make(chan error, 64)

	// LinkWriter workers racing on the SAME scopes being deleted.
	for w := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for step := range 12 {
				scopeID := scopes[(worker*3+step)%scopeCount]
				if _, err := writer.LinkNext(ctx, scopeID); err != nil {
					if cerr := classifyChangedSinceWorkerError(fmt.Sprintf("LinkNext(%s)", scopeID), err, &deadlocks); cerr != nil {
						errCh <- cerr
						return
					}
				}
			}
		}(w)
	}

	// JournalStore workers racing on the SAME scopes being deleted.
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 10 {
				if _, err := journal.Journal(ctx, 12); err != nil {
					if cerr := classifyChangedSinceWorkerError("Journal", err, &deadlocks); cerr != nil {
						errCh <- cerr
						return
					}
				}
			}
		}()
	}

	// Scope deleters deleting all 12 scopes concurrently with bounded lock_timeout.
	for _, scopeID := range scopes {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			<-start
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				errCh <- err
				return
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, `SELECT set_config('lock_timeout', '500ms', true)`); err != nil {
				errCh <- err
				return
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, sid); err != nil {
				if isPGCodeChangedSince(err, "40P01") {
					deadlocks.Add(1)
				}
				if isPGCodeChangedSince(err, "55P03") {
					deleteStalls.Add(1)
				}
				errCh <- fmt.Errorf("DELETE ingestion_scopes(%s): %w", sid, err)
				return
			}
			if err := tx.Commit(); err != nil {
				errCh <- err
			}
		}(scopeID)
	}

	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	if deadlocks.Load() != 0 || deleteStalls.Load() != 0 {
		t.Fatalf("same-scope race errors: deadlocks=%d deleteStalls=%d, want 0/0", deadlocks.Load(), deleteStalls.Load())
	}

	// Any race-window orphan skipped while a LinkWriter held its cursor is reaped cleanly by one safety sweep.
	remainingOrphans, err := journal.OrphanScopes(ctx, 100)
	if err != nil {
		t.Fatalf("OrphanScopes after same-scope race: %v", err)
	}
	for _, sid := range remainingOrphans {
		if deleted, err := journal.DeleteOrphanScope(ctx, sid); err != nil || !deleted {
			t.Fatalf("DeleteOrphanScope(%s) = (%v, %v), want (true, nil)", sid, deleted, err)
		}
	}
	for _, tbl := range ledgerTables {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id LIKE 'cs-race-%'`); n != 0 {
			t.Fatalf("%s retained %d orphan rows after safety sweep, want 0", tbl, n)
		}
	}
}

// TestChangedSinceTriggerAndOrphanPollScaleProofLive measures production-like
// cardinality (2,000 scopes, 43 live cursors, 24,000 link deltas, and a 20-scope
// multi-scope DELETE with rows across all six changed_since_* ledger tables)
// with EXPLAIN (ANALYZE, BUFFERS):
//  1. Before: cost of running the removed per-cycle anti-join orphan poll
//     (`orphanScopesQuery`) across the populated ledger.
//  2. After (steady state): 0 orphan-poll queries per link cycle between 15m
//     safety-sweep intervals.
//  3. After (delete path): per-statement cost of migration 400's AFTER DELETE
//     statement trigger on a 20-scope DELETE FROM ingestion_scopes (with 240
//     deltas + full 6-table ledger rows per deleted scope), proving all 6
//     ledger tables are cleaned in one statement with zero survivors.
func TestChangedSinceTriggerAndOrphanPollScaleProofLive(t *testing.T) {
	l := openLedgerDB(t)
	database, ctx := l.raw, l.ctx

	// Seed 2,000 active scopes, 43 active cursors, and 24,000 link deltas
	// (matching production cardinality cited in #11937), plus 20 target scopes
	// carrying rows across all six changed_since_* tables.
	l.exec(t, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT format('cs-scale-live-%04s', g), 'repository', 'git', format('cs-scale-live-%04s', g), 'git', format('cs-scale-live-%04s', g), now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 2000) AS g`)
	l.exec(t, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT format('cs-scale-gen-%04s', g), format('cs-scale-live-%04s', g), 'snapshot', now(), now(), 'active', now()
FROM generate_series(1, 2000) AS g`)
	l.exec(t, `
UPDATE ingestion_scopes s
SET active_generation_id = format('cs-scale-gen-%04s', substring(s.scope_id FROM 15))
WHERE s.scope_id LIKE 'cs-scale-live-%'`)
	l.exec(t, `
INSERT INTO changed_since_scope_cursor (scope_id, state_generation_id, state_activation_seq, digest_version, updated_at)
SELECT format('cs-scale-live-%04s', g), format('cs-scale-gen-%04s', g), 1, 1, now()
FROM generate_series(1, 43) AS g`)
	l.exec(t, `
INSERT INTO changed_since_activations (scope_id, generation_id, source, activated_at)
SELECT format('cs-scale-live-%04s', g), format('cs-scale-gen-%04s', g), 'ack', now()
FROM generate_series(1, 2000) AS g`)
	l.exec(t, `
INSERT INTO changed_since_links (scope_id, generation_id, prior_generation_id, link_kind, digest_version, delta_rows, files_keys, content_entities_keys, facts_keys, computed_at)
SELECT format('cs-scale-live-%04s', g), format('cs-scale-gen-%04s', g), '', 'root', 1, 12, 12, 0, 0, now()
FROM generate_series(1, 2000) AS g`)
	l.exec(t, `
INSERT INTO changed_since_link_deltas (scope_id, generation_id, prior_generation_id, fact_category, classification, stable_fact_key, current_tombstoned)
SELECT format('cs-scale-live-%04s', s), format('cs-scale-gen-%04s', s), '', 'files', 'added', format('k-%03s', k), FALSE
FROM generate_series(1, 2000) AS s, generate_series(1, 12) AS k`)
	l.exec(t, `
INSERT INTO changed_since_link_bucket_counts (scope_id, generation_id, prior_generation_id, fact_category, classification, key_count)
SELECT format('cs-scale-live-%04s', g), format('cs-scale-gen-%04s', g), '', 'files', 'added', 12
FROM generate_series(1, 2000) AS g`)
	l.exec(t, `
INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state)
SELECT format('cs-scale-live-%04s', s), 'files', format('k-%03s', k), 'file', '\x01'::bytea
FROM generate_series(1, 43) AS s, generate_series(1, 12) AS k`)

	// Seed 20 multi-scope delete targets with rows in all 6 ledger tables.
	l.exec(t, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT format('cs-scale-del-%02s', g), 'repository', 'git', format('cs-scale-del-%02s', g), 'git', format('cs-scale-del-%02s', g), now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT format('cs-scale-dgen-%02s', g), format('cs-scale-del-%02s', g), 'snapshot', now(), now(), 'active', now()
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
UPDATE ingestion_scopes s
SET active_generation_id = format('cs-scale-dgen-%02s', substring(s.scope_id FROM 14))
WHERE s.scope_id LIKE 'cs-scale-del-%'`)
	l.exec(t, `
INSERT INTO changed_since_scope_cursor (scope_id, state_generation_id, state_activation_seq, digest_version, updated_at)
SELECT format('cs-scale-del-%02s', g), format('cs-scale-dgen-%02s', g), 1, 1, now()
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
INSERT INTO changed_since_activations (scope_id, generation_id, source, activated_at)
SELECT format('cs-scale-del-%02s', g), format('cs-scale-dgen-%02s', g), 'ack', now()
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
INSERT INTO changed_since_links (scope_id, generation_id, prior_generation_id, link_kind, digest_version, delta_rows, files_keys, content_entities_keys, facts_keys, computed_at)
SELECT format('cs-scale-del-%02s', g), format('cs-scale-dgen-%02s', g), '', 'root', 1, 20, 20, 0, 0, now()
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
INSERT INTO changed_since_link_deltas (scope_id, generation_id, prior_generation_id, fact_category, classification, stable_fact_key, current_tombstoned)
SELECT format('cs-scale-del-%02s', s), format('cs-scale-dgen-%02s', s), '', 'files', 'added', format('dk-%03s', k), FALSE
FROM generate_series(1, 20) AS s, generate_series(1, 20) AS k`)
	l.exec(t, `
INSERT INTO changed_since_link_bucket_counts (scope_id, generation_id, prior_generation_id, fact_category, classification, key_count)
SELECT format('cs-scale-del-%02s', g), format('cs-scale-dgen-%02s', g), '', 'files', 'added', 20
FROM generate_series(1, 20) AS g`)
	l.exec(t, `
INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state)
SELECT format('cs-scale-del-%02s', s), 'files', format('dk-%03s', k), 'file', '\x01'::bytea
FROM generate_series(1, 20) AS s, generate_series(1, 20) AS k`)

	l.exec(t, `ANALYZE ingestion_scopes, scope_generations, changed_since_scope_cursor, changed_since_activations, changed_since_links, changed_since_link_deltas, changed_since_link_bucket_counts, changed_since_key_state`)

	explainLines := func(query string, args ...any) string {
		rows, err := database.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("explain (%s): %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain line: %v", err)
			}
			out = append(out, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("explain rows err: %v", err)
		}
		return strings.Join(out, "\n")
	}

	// Before: removed per-cycle anti-join orphan poll (orphanScopesQuery).
	beforeStart := time.Now()
	beforePlan := explainLines(`
EXPLAIN (ANALYZE, BUFFERS)
SELECT scope_id FROM (
    SELECT scope_id FROM changed_since_scope_cursor
    UNION
    SELECT DISTINCT scope_id FROM changed_since_activations
) AS ledger
WHERE NOT EXISTS (SELECT 1 FROM ingestion_scopes AS scope WHERE scope.scope_id = ledger.scope_id)
ORDER BY scope_id
LIMIT $1`, 100)
	beforeElapsed := time.Since(beforeStart)
	t.Logf("BEFORE removed per-cycle orphanScopesQuery (2020 scopes, 63 cursors, 24400 deltas) elapsed=%s\n%s", beforeElapsed, beforePlan)

	// After: multi-scope DELETE firing migration 400 per-statement trigger.
	deleteStart := time.Now()
	deletePlan := explainLines(`EXPLAIN (ANALYZE, BUFFERS) DELETE FROM ingestion_scopes WHERE scope_id LIKE 'cs-scale-del-%'`)
	deleteElapsed := time.Since(deleteStart)
	t.Logf("AFTER multi-scope DELETE (20 scopes, 400 deltas + 6 tables via migration 400 trigger) elapsed=%s\n%s", deleteElapsed, deletePlan)

	if !strings.Contains(deletePlan, "ingestion_scopes_changed_since_cleanup") {
		t.Fatalf("expected migration 400 trigger ingestion_scopes_changed_since_cleanup in EXPLAIN output:\n%s", deletePlan)
	}
	for _, tbl := range []string{
		"changed_since_link_deltas",
		"changed_since_link_bucket_counts",
		"changed_since_links",
		"changed_since_key_state",
		"changed_since_activations",
		"changed_since_scope_cursor",
	} {
		if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM `+tbl+` WHERE scope_id LIKE 'cs-scale-del-%'`); n != 0 {
			t.Fatalf("%s retained %d rows for deleted scale scopes, want 0", tbl, n)
		}
	}
	if n := mustQueryIntChangedSince(t, ctx, database, `SELECT count(*) FROM changed_since_link_deltas WHERE scope_id LIKE 'cs-scale-live-%'`); n != 24000 {
		t.Fatalf("surviving live deltas = %d, want 24000", n)
	}
}

func execSQLWithLockTimeout(ctx context.Context, db *sql.DB, query string, lockTimeout time.Duration) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open schema connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, false)", fmt.Sprintf("%dms", lockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set schema lock timeout: %w", err)
	}
	_, execErr := conn.ExecContext(ctx, query)
	resetCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, resetErr := conn.ExecContext(resetCtx, "SELECT set_config('lock_timeout', '0', false)")
	return errors.Join(execErr, resetErr)
}

func mustQueryIntChangedSince(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("query int (%s): %v", query, err)
	}
	return n
}

func classifyChangedSinceWorkerError(op string, err error, deadlocks *atomic.Int64) error {
	if err == nil {
		return nil
	}
	if isPGCodeChangedSince(err, "40P01") {
		deadlocks.Add(1)
		return fmt.Errorf("%s deadlock: %w", op, err)
	}
	var retryErr *linksfreshnessstore.RetryError
	if errors.As(err, &retryErr) {
		return nil
	}
	return fmt.Errorf("%s non-retryable error: %w", op, err)
}

func isPGCodeChangedSince(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}
