// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7427 PR3 disposable PostgreSQL 18 proof of migration 191's budget exhaustion through the tracked migrator (200 ms lock_timeout, 1.5 s retry budget): a terms-parent holder (NOWAIT refusal naming the relation) and a scope_generations holder (lock timeout) each make the run fail with 55P03 naming the migration and the budget, log the lock_wait warning, keep all 65 keys, leave no relation lock on the connection and record nothing in the ledger, and a later run after the holder ends drops the key; enrolled in the live-postgres-readiness runner; bridges the family ESHU_GENERATION_RETENTION_PROOF_DSN onto ESHU_POSTGRES_TEST_DSN. local run passed both cases in 3.8s of test time on PostgreSQL 18.6 on 2026-10-16
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// termsForeignKeyDrop191SQL is the frozen pre-squash 191 drop block,
// applied verbatim through the tracked migrator below (Wave 2A folded
// 191 into the baseline final catalog, which carries no such key).
const termsForeignKeyDrop191SQL = `DO $$
DECLARE
    foreign_key record;
BEGIN
    FOR foreign_key IN
        SELECT constraint_row.conrelid::regclass::text AS table_name, constraint_row.conname
        FROM pg_constraint AS constraint_row
        JOIN pg_attribute AS column_row
          ON column_row.attrelid = constraint_row.conrelid
         AND column_row.attnum = ANY (constraint_row.conkey)
        WHERE constraint_row.contype = 'f'
          AND constraint_row.conparentid = 0
          AND constraint_row.confrelid = to_regclass('scope_generations')
          AND column_row.attname = 'generation_id'
          AND (constraint_row.conrelid = to_regclass('eshu_search_index_terms')
               OR constraint_row.conrelid IN (
                   SELECT inheritance.inhrelid
                   FROM pg_inherits AS inheritance
                   WHERE inheritance.inhparent = to_regclass('eshu_search_index_terms')))
        -- Leaf keys first, the parent's last. Only a key a leaf carries on its
        -- own qualifies (conparentid = 0); an inherited leaf key listed first
        -- would fail with "cannot drop inherited constraint".
        ORDER BY constraint_row.conrelid = to_regclass('eshu_search_index_terms'), constraint_row.conname
    LOOP
        LOCK TABLE scope_generations IN ACCESS EXCLUSIVE MODE;
        LOCK TABLE eshu_search_index_terms IN ACCESS EXCLUSIVE MODE NOWAIT;
        EXECUTE format('ALTER TABLE %s DROP CONSTRAINT IF EXISTS %I', foreign_key.table_name, foreign_key.conname);
    END LOOP;
END $$;`

// termsForeignKeyDropDefinition is migration 191 (#7427 PR3) as the tracked
// migrator applies it: the frozen statement bytes under the retired
// definition's name and path shape.
func termsForeignKeyDropDefinition(t *testing.T) Definition {
	t.Helper()
	return Definition{
		Name: "eshu_search_index_terms_drop_generation_fk",
		Path: "test/191_eshu_search_index_terms_drop_generation_fk.sql",
		SQL:  termsForeignKeyDrop191SQL,
	}
}

// countTermsGenerationForeignKeys counts the keys from the terms parent or
// any leaf to scope_generations.
func countTermsGenerationForeignKeys(t *testing.T, ctx context.Context, database *sql.DB) int {
	t.Helper()
	var count int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM pg_constraint AS constraint_row
WHERE constraint_row.contype = 'f'
  AND constraint_row.confrelid = to_regclass('scope_generations')
  AND (constraint_row.conrelid = to_regclass('eshu_search_index_terms')
       OR constraint_row.conrelid IN (
           SELECT inhrelid FROM pg_inherits WHERE inhparent = to_regclass('eshu_search_index_terms')))`).Scan(&count); err != nil {
		t.Fatalf("count terms generation foreign keys: %v", err)
	}
	return count
}

// migrationLedgerHas reports whether the tracked migrator recorded path.
func migrationLedgerHas(t *testing.T, ctx context.Context, database *sql.DB, path string) bool {
	t.Helper()
	var recorded bool
	if err := database.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM eshu_schema_migrations WHERE path = $1)`,
		path).Scan(&recorded); err != nil {
		t.Fatalf("read migration ledger: %v", err)
	}
	return recorded
}

// TestTermsForeignKeyDropFailsCleanlyWhenItsLockStaysBusyLive is migration
// 191's budget exhaustion path, through the tracked migrator with a short
// lock_timeout and retry budget. A holder keeps one of the two tables the
// drop needs for longer than the whole budget: the terms parent (the drop's
// NOWAIT fails at once) or scope_generations (the drop's wait reaches
// lock_timeout). Each time the run fails with a 55P03 error that names the
// migration and the budget, logs the lock_wait warning, leaves all 65 keys in
// place (no partial drop), leaves no relation lock on its connection, and
// records nothing in the ledger, so a later run after the holder ends applies
// the migration.
func TestTermsForeignKeyDropFailsCleanlyWhenItsLockStaysBusyLive(t *testing.T) {
	bridgeRetentionFamilyDSN(t)
	database, ctx := openGenerationRetentionMigratedSchema(t)
	database.SetMaxOpenConns(4)
	definition := termsForeignKeyDropDefinition(t)

	for _, held := range []struct {
		name, lock string
		names      string
	}{
		// NOWAIT on the parent: refused at once, naming the relation.
		{
			"terms parent held", "LOCK TABLE eshu_search_index_terms IN ACCESS SHARE MODE",
			`could not obtain lock on relation "eshu_search_index_terms"`,
		},
		// The bounded wait for scope_generations reaches lock_timeout.
		{
			"scope_generations held", "LOCK TABLE scope_generations IN ROW SHARE MODE",
			"canceling statement due to lock timeout",
		},
	} {
		t.Run(held.name, func(t *testing.T) {
			if _, err := database.ExecContext(ctx, `ALTER TABLE eshu_search_index_terms ADD CONSTRAINT eshu_search_index_terms_generation_id_fkey
FOREIGN KEY (generation_id) REFERENCES scope_generations(generation_id) ON DELETE CASCADE`); err != nil {
				t.Fatalf("restore the terms foreign key: %v", err)
			}
			if _, err := database.ExecContext(ctx, `DELETE FROM eshu_schema_migrations WHERE path = $1`, definition.Path); err != nil {
				t.Fatalf("forget %s in the ledger: %v", definition.Path, err)
			}
			holder, err := database.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin holder: %v", err)
			}
			defer func() { _ = holder.Rollback() }()
			if _, err := holder.ExecContext(ctx, held.lock); err != nil {
				t.Fatalf("holder: %v", err)
			}

			conn, err := database.Conn(ctx)
			if err != nil {
				t.Fatalf("open migrator connection: %v", err)
			}
			defer func() { _ = conn.Close() }()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			executor := schemaConnectionExecutor{database: SQLDB{DB: database}, conn: conn, logger: logger}
			started := time.Now()
			err = executor.applyTrackedDefinitions(ctx, []Definition{definition}, schemaStatementBounds{
				lockTimeout:     200 * time.Millisecond,
				lockRetryBudget: 1500 * time.Millisecond,
			}, logger)
			elapsed := time.Since(started)
			if err == nil {
				t.Fatal("migration 191 with its lock held for the whole budget succeeded, want a clean failure")
			}
			for _, want := range []string{"apply " + definition.Name, "lock retry budget", definition.Path, held.names, "55P03"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("bootstrap error %q does not name %q", err, want)
				}
			}
			if !coordination.IsLockNotAvailable(err) {
				t.Errorf("bootstrap error lost its 55P03 classification: %v", err)
			}
			if elapsed > 10*time.Second {
				t.Errorf("exhausted bootstrap took %s, want it bounded by the 1.5 s budget plus one backoff", elapsed)
			}
			if !strings.Contains(logs.String(), "event_name=bootstrap.postgres.migration.lock_wait") {
				t.Errorf("migrator logged no lock_wait warning before failing:\n%s", logs.String())
			}
			if migrationLedgerHas(t, ctx, database, definition.Path) {
				t.Error("failed migration 191 was recorded in the ledger; the next run would skip it")
			}
			if got := countTermsGenerationForeignKeys(t, ctx, database); got != 65 {
				t.Errorf("terms foreign keys after the failed run = %d, want all 65 (no partial drop)", got)
			}
			var leftLocks int
			if err := conn.QueryRowContext(ctx, `
SELECT count(*) FROM pg_locks AS lock_row
WHERE lock_row.pid = pg_backend_pid() AND lock_row.locktype = 'relation'
  AND (lock_row.relation IN (to_regclass('eshu_search_index_terms'), to_regclass('scope_generations'))
       OR lock_row.relation IN (SELECT inhrelid FROM pg_inherits WHERE inhparent = to_regclass('eshu_search_index_terms')))`).Scan(&leftLocks); err != nil {
				t.Fatalf("read the migrator connection's locks: %v", err)
			}
			if leftLocks != 0 {
				t.Errorf("the failed run left %d relation locks on its connection, want none", leftLocks)
			}
			t.Logf("operator-visible error after %s: %v", elapsed.Round(time.Millisecond), err)

			if err := holder.Commit(); err != nil {
				t.Fatalf("holder commit: %v", err)
			}
			if err := executor.applyTrackedDefinitions(ctx, []Definition{definition}, schemaStatementBounds{
				lockTimeout:     5 * time.Second,
				lockRetryBudget: 30 * time.Second,
			}, logger); err != nil {
				t.Fatalf("migration 191 after the holder ended: %v", err)
			}
			if got := countTermsGenerationForeignKeys(t, ctx, database); got != 0 {
				t.Errorf("terms foreign keys after the later run = %d, want none", got)
			}
			if !migrationLedgerHas(t, ctx, database, definition.Path) {
				t.Error("the later run did not record migration 191 in the ledger")
			}
		})
	}
}
