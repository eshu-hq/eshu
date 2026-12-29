// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"
)

// crossScopeCompletionQueue093SQL is the frozen pre-squash 093
// completion-queue migration, replayed verbatim below (Wave 2A folded
// 093 into 001_baseline.sql; the baseline CREATE TABLE form cannot
// re-add columns dropped from an existing fact_work_items, and its
// trigger definitions reference those columns). The leading upgrade
// lock guard keeps a lock-timed-out first apply all-or-nothing.
const crossScopeCompletionQueue093SQL = `
DO $upgrade_lock$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM (VALUES
            ('cross_scope_replay_required'),
            ('cross_scope_completion_ack_epoch')
        ) AS required(attname)
        WHERE NOT EXISTS (
            SELECT 1
            FROM pg_attribute
            WHERE attrelid = 'fact_work_items'::regclass
              AND pg_attribute.attname = required.attname
              AND NOT attisdropped
        )
    ) THEN
        LOCK TABLE fact_work_items IN ACCESS EXCLUSIVE MODE;
    END IF;
END;
$upgrade_lock$;
CREATE TABLE IF NOT EXISTS cross_scope_completion_events (
    event_id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    producer_domain TEXT NOT NULL,
    producer_item_count BIGINT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    lease_owner TEXT NULL,
    claim_until TIMESTAMPTZ NULL,
    visible_at TIMESTAMPTZ NULL,
    claim_epoch BIGINT NOT NULL DEFAULT 0,
    failure_message TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT cross_scope_completion_events_producer_domain_check
        CHECK (producer_domain IN ('ci_cd_run_correlation', 'container_image_identity')),
    CONSTRAINT cross_scope_completion_events_status_check
        CHECK (status IN ('pending', 'claimed', 'running', 'retrying')),
    CONSTRAINT cross_scope_completion_events_items_check
        CHECK (producer_item_count > 0),
    CONSTRAINT cross_scope_completion_events_lease_shape_check CHECK (
        (
            status IN ('pending', 'retrying')
            AND lease_owner IS NULL
            AND claim_until IS NULL
        ) OR (
            status IN ('claimed', 'running')
            AND NULLIF(BTRIM(lease_owner), '') IS NOT NULL
            AND claim_until IS NOT NULL
        )
    )
);
CREATE INDEX IF NOT EXISTS cross_scope_completion_events_pending_idx
    ON cross_scope_completion_events (
        producer_domain, status, visible_at, event_id
    )
    WHERE status IN ('pending', 'claimed', 'running', 'retrying');
CREATE UNIQUE INDEX IF NOT EXISTS cross_scope_completion_events_queued_domain_uniq
    ON cross_scope_completion_events (producer_domain)
    WHERE status IN ('pending', 'retrying');
CREATE UNIQUE INDEX IF NOT EXISTS cross_scope_completion_events_live_domain_uniq
    ON cross_scope_completion_events (producer_domain)
    WHERE status IN ('claimed', 'running');
DO $columns$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_attribute
        WHERE attrelid = 'fact_work_items'::regclass
          AND attname = 'cross_scope_replay_required'
          AND NOT attisdropped
    ) THEN
        ALTER TABLE fact_work_items
            ADD COLUMN cross_scope_replay_required
                BOOLEAN NOT NULL DEFAULT FALSE;
    END IF;
    IF NOT EXISTS (
        SELECT 1
        FROM pg_attribute
        WHERE attrelid = 'fact_work_items'::regclass
          AND attname = 'cross_scope_completion_ack_epoch'
          AND NOT attisdropped
    ) THEN
        ALTER TABLE fact_work_items
            ADD COLUMN cross_scope_completion_ack_epoch
                BIGINT NOT NULL DEFAULT 0;
    END IF;
END;
$columns$;
CREATE TABLE IF NOT EXISTS cross_scope_completion_upgrade_markers (
    marker_name TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL
);
CREATE OR REPLACE FUNCTION enforce_cross_scope_required_replay()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
	IF NEW.status <> 'succeeded' THEN
		NEW.cross_scope_replay_required := FALSE;
		RETURN NEW;
	END IF;
    NEW.status := 'pending';
    NEW.attempt_count := 0;
    NEW.container_image_identity_v2_authorized_status := CASE
        WHEN NEW.container_image_identity_v2_required THEN 'pending'
        ELSE ''
    END;
    NEW.container_image_identity_v3_authorized_status := CASE
        WHEN NEW.container_image_identity_v3_required THEN 'pending'
        ELSE ''
    END;
    NEW.lease_owner := NULL;
    NEW.claim_until := NULL;
    NEW.visible_at := clock_timestamp();
    NEW.next_attempt_at := NULL;
    NEW.updated_at := clock_timestamp();
    NEW.reopened_at := NEW.updated_at;
    NEW.last_requeue_reason := 'cross_scope_replay';
    NEW.cross_scope_replay_required := FALSE;
    NEW.failure_class := NULL;
    NEW.failure_message := NULL;
    NEW.failure_details := NULL;
    RETURN NEW;
END;
$$;
DO $trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'fact_work_items'::regclass
          AND tgname = 'fact_work_items_enforce_cross_scope_required_replay'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER fact_work_items_enforce_cross_scope_required_replay
        BEFORE UPDATE OF status ON fact_work_items
        FOR EACH ROW
        WHEN (
            OLD.cross_scope_replay_required
            AND OLD.stage = 'reducer'
            AND OLD.status IN ('claimed', 'running')
            AND NEW.status IN ('succeeded', 'retrying', 'dead_letter', 'failed')
        )
        EXECUTE FUNCTION enforce_cross_scope_required_replay();
    END IF;
END;
$trigger$;
CREATE OR REPLACE FUNCTION enqueue_cross_scope_completion_event()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    emitted_at TIMESTAMPTZ := clock_timestamp();
BEGIN
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at
    )
    VALUES (
        NEW.domain, 1, 'pending',
        emitted_at + INTERVAL '250 milliseconds', emitted_at, emitted_at
    )
    ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
        producer_item_count =
            cross_scope_completion_events.producer_item_count +
            EXCLUDED.producer_item_count,
        visible_at = CASE
            WHEN cross_scope_completion_events.status = 'retrying'
                THEN cross_scope_completion_events.visible_at
            ELSE LEAST(
                cross_scope_completion_events.created_at + INTERVAL '2 seconds',
                EXCLUDED.visible_at
            )
        END,
        updated_at = EXCLUDED.updated_at;
    RETURN NEW;
END;
$$;
DO $trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'fact_work_items'::regclass
          AND tgname = 'fact_work_items_cross_scope_completion'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER fact_work_items_cross_scope_completion
        AFTER UPDATE OF status ON fact_work_items
        FOR EACH ROW
        WHEN (
            OLD.stage = 'reducer'
            AND NEW.stage = 'reducer'
            AND OLD.domain = NEW.domain
            AND NEW.domain IN ('ci_cd_run_correlation', 'container_image_identity')
            AND OLD.status IN ('claimed', 'running')
            AND NEW.status = 'succeeded'
            AND OLD.cross_scope_completion_ack_epoch = NEW.cross_scope_completion_ack_epoch
        )
        EXECUTE FUNCTION enqueue_cross_scope_completion_event();
    END IF;
END;
$trigger$;
`

func crossScopeCompletionQueueDefinition() Definition {
	return Definition{
		Name: "cross_scope_completion_queue",
		Path: "test/093_cross_scope_completion_queue.sql",
		SQL:  crossScopeCompletionQueue093SQL,
	}
}

func TestCrossScopeCompletionQueueMigrationLifecycleLive(t *testing.T) {
	db := openContainerImageIdentityAckCapabilityProofDB(t)
	db.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	migration := crossScopeCompletionQueueDefinition()

	if _, err := db.ExecContext(ctx, `
DROP TABLE cross_scope_completion_events;
DROP TABLE cross_scope_completion_upgrade_markers;
ALTER TABLE fact_work_items
    DROP COLUMN cross_scope_replay_required CASCADE,
    DROP COLUMN cross_scope_completion_ack_epoch CASCADE;
DROP FUNCTION enforce_cross_scope_required_replay();
DROP FUNCTION enqueue_cross_scope_completion_event()
`); err != nil {
		t.Fatalf("reset completion queue migration: %v", err)
	}

	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin completion migration blocker: %v", err)
	}
	if _, err := blocker.ExecContext(ctx, "LOCK TABLE fact_work_items IN ROW EXCLUSIVE MODE"); err != nil {
		_ = blocker.Rollback()
		t.Fatalf("lock completion migration target: %v", err)
	}
	applyErr := ApplyDefinitionsWithLockTimeout(
		ctx,
		SQLDB{DB: db},
		[]Definition{migration},
		100*time.Millisecond,
	)
	if applyErr == nil {
		_ = blocker.Rollback()
		t.Fatal("first completion migration under writer lock succeeded, want lock timeout")
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatalf("release completion migration blocker: %v", err)
	}
	assertCrossScopeCompletionMigrationAbsent(t, ctx, db)

	if err := ApplyDefinitions(ctx, SQLDB{DB: db}, []Definition{migration}); err != nil {
		t.Fatalf("apply completion queue migration after lock release: %v", err)
	}
	before := readCrossScopeCompletionTriggerOIDs(t, ctx, db)

	const (
		writerID         = "reducer_5740_migration_writer"
		writerScope      = "repository:5740-migration-writer"
		writerGeneration = "generation:5740-migration-writer"
	)
	seedContainerImageIdentityAckScope(t, ctx, db, writerScope)
	seedContainerImageIdentityAckGeneration(t, ctx, db, writerScope, writerGeneration)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    conflict_domain, conflict_key, payload, created_at, updated_at
) VALUES (
    $1, $2, $3,
    'reducer', 'runtime_resolution', 'pending', 'intent', $1,
    to_jsonb(repeat('x', 32768)), clock_timestamp(), clock_timestamp()
)
`, writerID, writerScope, writerGeneration); err != nil {
		t.Fatalf("seed completion migration writer: %v", err)
	}
	writes := runCrossScopeCompletionWriter(t, ctx, db, writerID, func() error {
		return ApplyDefinitionsWithLockTimeout(
			ctx,
			SQLDB{DB: db},
			[]Definition{migration},
			500*time.Millisecond,
		)
	})
	if writes == 0 {
		t.Fatal("completion migration reapply admitted no concurrent writer")
	}
	after := readCrossScopeCompletionTriggerOIDs(t, ctx, db)
	if before != after {
		t.Fatalf("completion migration reapply changed trigger OIDs: before=%v after=%v", before, after)
	}
}

func assertCrossScopeCompletionMigrationAbsent(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, table := range []string{
		"cross_scope_completion_events",
		"cross_scope_completion_upgrade_markers",
	} {
		var tableName sql.NullString
		if err := db.QueryRowContext(
			ctx,
			"SELECT to_regclass(current_schema() || '.' || $1)::text",
			table,
		).Scan(&tableName); err != nil {
			t.Fatalf("read completion table %s after failed migration: %v", table, err)
		}
		if tableName.Valid {
			t.Fatalf("failed completion migration retained table %q", tableName.String)
		}
	}
	var columnCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_attribute
WHERE attrelid = 'fact_work_items'::regclass
  AND attname IN ('cross_scope_replay_required', 'cross_scope_completion_ack_epoch')
  AND NOT attisdropped
`).Scan(&columnCount); err != nil {
		t.Fatalf("read completion columns after failed migration: %v", err)
	}
	if columnCount != 0 {
		t.Fatalf("failed completion migration retained %d columns", columnCount)
	}
	var functionCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_proc AS procedure
JOIN pg_namespace AS namespace ON namespace.oid = procedure.pronamespace
WHERE namespace.nspname = current_schema()
  AND procedure.proname IN (
      'enforce_cross_scope_required_replay',
      'enqueue_cross_scope_completion_event'
  )
`).Scan(&functionCount); err != nil {
		t.Fatalf("read completion functions after failed migration: %v", err)
	}
	if functionCount != 0 {
		t.Fatalf("failed completion migration retained %d functions", functionCount)
	}
	var triggerCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_trigger
WHERE tgrelid = 'fact_work_items'::regclass
  AND tgname IN (
      'fact_work_items_enforce_cross_scope_required_replay',
      'fact_work_items_cross_scope_completion'
  )
  AND NOT tgisinternal
`).Scan(&triggerCount); err != nil {
		t.Fatalf("read completion triggers after failed migration: %v", err)
	}
	if triggerCount != 0 {
		t.Fatalf("failed completion migration retained %d triggers", triggerCount)
	}
}

type crossScopeCompletionTriggerOIDs struct {
	replay int64
	event  int64
}

func readCrossScopeCompletionTriggerOIDs(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
) crossScopeCompletionTriggerOIDs {
	t.Helper()
	var oids crossScopeCompletionTriggerOIDs
	if err := db.QueryRowContext(ctx, `
SELECT
    MAX(oid) FILTER (WHERE tgname = 'fact_work_items_enforce_cross_scope_required_replay'),
    MAX(oid) FILTER (WHERE tgname = 'fact_work_items_cross_scope_completion')
FROM pg_trigger
WHERE tgrelid = 'fact_work_items'::regclass
  AND NOT tgisinternal
`).Scan(&oids.replay, &oids.event); err != nil {
		t.Fatalf("read completion trigger OIDs: %v", err)
	}
	if oids.replay == 0 || oids.event == 0 {
		t.Fatalf("completion trigger OIDs incomplete: %v", oids)
	}
	return oids
}

func runCrossScopeCompletionWriter(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	whileWriting func() error,
) int64 {
	t.Helper()
	writerCtx, stopWriter := context.WithCancel(ctx)
	var writes atomic.Int64
	writerDone := make(chan error, 1)
	writerStarted := make(chan struct{})
	go func() {
		for writerCtx.Err() == nil {
			if _, err := db.ExecContext(writerCtx, `
UPDATE fact_work_items SET updated_at = clock_timestamp() WHERE work_item_id = $1
`, workItemID); err != nil {
				if writerCtx.Err() != nil {
					writerDone <- nil
					return
				}
				writerDone <- err
				return
			}
			if writes.Add(1) == 1 {
				close(writerStarted)
			}
		}
		writerDone <- nil
	}()
	select {
	case <-writerStarted:
	case err := <-writerDone:
		stopWriter()
		t.Fatalf("completion definition writer before apply: %v", err)
	}
	err := whileWriting()
	stopWriter()
	writerErr := <-writerDone
	if err != nil {
		t.Fatalf("apply completion definition with concurrent writer: %v", err)
	}
	if writerErr != nil {
		t.Fatalf("completion definition concurrent writer: %v", writerErr)
	}
	return writes.Load()
}
