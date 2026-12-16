// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

const containerImageIdentityV3MigrationRows = 10_000

type containerImageIdentityV3MigrationCatalog struct {
	supportSetTableOID int64
	supportTableOID    int64
	stateTableOID      int64
	viewOID            int64
	constraintOID      int64
	resetTriggerOID    int64
	rejectTriggerOID   int64
	activationEpoch    int64
}

func TestContainerImageIdentityV3MigrationPopulatedUpgradeLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the populated digest-v3 migration proof")
	}
	preUpgrade, upgrade := containerImageIdentityV3UpgradeDefinitions(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	// The upgrade set installs the lane's public-only authority migrations,
	// so the proof bootstraps a fresh database (public schema, where the 241
	// guard passes) instead of an isolated schema, where it fails closed.
	// The pre-v3/upgrade split still proves the historical upgrade; only the
	// isolation unit changed from schema to database.
	db := openDisposablePublicBootstrapDB(t, dsn,
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		"set ESHU_POSTGRES_TEST_DSN to run the populated digest-v3 migration proof",
		func(applyCtx context.Context, database *sql.DB) error {
			return ApplyDefinitions(applyCtx, SQLDB{DB: database}, preUpgrade)
		})
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(5)
	exec := SQLDB{DB: db}
	seedContainerImageIdentityV3MigrationRows(t, ctx, db)

	proveContainerImageIdentityV3MigrationLockTimeout(t, ctx, exec, upgrade, db)
	firstDuration := applyContainerImageIdentityV3MigrationWithConcurrentScope(
		t, ctx, exec, upgrade, db,
	)
	if firstDuration > 10*time.Second {
		t.Fatalf("populated first digest-v3 migration = %s, want <= 10s", firstDuration)
	}
	assertContainerImageIdentityV3MigrationRows(t, ctx, db, containerImageIdentityV3MigrationRows)
	first := readContainerImageIdentityV3MigrationCatalog(t, ctx, db)

	// The repeat covers the pinned 092..097 v3 chain minus the 096 fence.
	// The 096 fence rides the first apply in chain order, but it cannot join
	// the writer-held repeat: its top-level ADD COLUMN IF NOT EXISTS and
	// DROP/CREATE TRIGGER take fact_work_items locks even when they are
	// logical no-ops, while the 092/093 DDL guards with procedural IF NOT
	// EXISTS and never issues a lock-taking statement on re-apply.
	// Production's migrator absorbs 096 through its lock-retry budget, but
	// the repeat holds writers open by design, so 096 is re-applied
	// standalone below to prove its own marker-gated idempotence.
	// Post-097 migrations ride the first apply only: they are independent
	// later work with their own rerun homes, and their unconditional DDL
	// must not be able to break this test's repeat contract.
	repeatUpgrade, fenceSeed := splitContainerImageIdentityV3RepeatDefinitions(t, upgrade)
	repeatDuration := repeatContainerImageIdentityV3MigrationWithWriters(
		t, ctx, exec, repeatUpgrade, db,
	)
	if repeatDuration > 2*time.Second {
		t.Fatalf("populated repeated digest-v3 migration = %s, want <= 2s", repeatDuration)
	}
	reapplyContainerImageIdentityV3FenceSeed(t, ctx, exec, fenceSeed)
	second := readContainerImageIdentityV3MigrationCatalog(t, ctx, db)
	if second != first {
		t.Fatalf("repeated migration changed catalog/state: first=%+v second=%+v", first, second)
	}
	assertContainerImageIdentityV3MigrationRows(t, ctx, db, containerImageIdentityV3MigrationRows)
	proveContainerImageIdentityV3FirstHeldPublication(t, ctx, db, first.activationEpoch)
	t.Logf("digest-v3 populated migration rows=%d first=%s repeat=%s", containerImageIdentityV3MigrationRows, firstDuration, repeatDuration)
}

func containerImageIdentityV3UpgradeDefinitions(t *testing.T) ([]Definition, []Definition) {
	t.Helper()
	// Order-based split at the 092 boundary: preUpgrade is the historical
	// pre-v3 world, upgrade is the v3 chain (092..097) plus everything after
	// it in true bootstrap order. A name-based split rotted when the 093/095
	// seeds landed inside the chain and referenced v3 columns from the pre
	// set (#7790); splitting on the migration number keeps every definition
	// behind its prerequisites no matter what lands later. All migration
	// files carry a 3-digit (plus optional letter) prefix, so a lexicographic
	// basename comparison is the version comparison.
	const boundary = "092"
	var preUpgrade, upgrade []Definition
	for _, definition := range BootstrapDefinitions() {
		if base := path.Base(definition.Path); base < boundary {
			preUpgrade = append(preUpgrade, definition)
		} else {
			upgrade = append(upgrade, definition)
		}
	}
	if len(preUpgrade) == 0 || len(upgrade) == 0 {
		t.Fatalf("digest-v3 split is empty: pre=%d upgrade=%d", len(preUpgrade), len(upgrade))
	}
	// Anchor the split: the upgrade must open with the 092 support store and
	// must contain the whole interleaved v3 chain, including the 093/095/096
	// definitions the name-based split dropped into the pre set.
	chainNames := map[string]struct{}{
		"container_image_identity_support_store":                  {},
		"container_image_identity_support_current_view":           {},
		"container_image_identity_current_facts_function":         {},
		"container_image_identity_current_support_facts_function": {},
		"cross_scope_completion_queue":                            {},
		"cross_scope_completion_upgrade_seed":                     {},
		"provenance_edge_identity_upgrade_seed":                   {},
		"container_image_identity_strength_precedence":            {},
	}
	seen := make(map[string]struct{}, len(chainNames))
	for _, definition := range upgrade {
		if _, ok := chainNames[definition.Name]; ok {
			seen[definition.Name] = struct{}{}
		}
	}
	if len(seen) != len(chainNames) {
		t.Fatalf("digest-v3 upgrade is missing chain definitions: seen %d of %d", len(seen), len(chainNames))
	}
	if upgrade[0].Name != "container_image_identity_support_store" {
		t.Fatalf("digest-v3 upgrade opens with %q, want the 092 support store", upgrade[0].Name)
	}
	return preUpgrade, upgrade
}

// splitContainerImageIdentityV3RepeatDefinitions partitions the upgrade set
// into the pinned 092..097 chain repeat set and the 096 provenance fence,
// which needs fact_work_items locks even for its no-op re-apply. Post-097
// definitions are dropped from the repeat: they ride the first apply only.
// Order is preserved. The count anchor forces a conscious decision if the
// historical chain ever gains a sibling.
func splitContainerImageIdentityV3RepeatDefinitions(t *testing.T, upgrade []Definition) ([]Definition, []Definition) {
	t.Helper()
	const (
		repeatFloor   = "092"
		repeatCeiling = "098"
		fenceName     = "provenance_edge_identity_upgrade_seed"
	)
	var repeat, fence []Definition
	for _, definition := range upgrade {
		base := path.Base(definition.Path)
		switch {
		case definition.Name == fenceName:
			fence = append(fence, definition)
		case base >= repeatFloor && base < repeatCeiling:
			repeat = append(repeat, definition)
		default:
			// Post-097: first-apply only, out of the repeat contract.
		}
	}
	if len(fence) != 1 {
		t.Fatalf("digest-v3 upgrade holds %d 096 fence definitions, want 1", len(fence))
	}
	if len(repeat) != 7 {
		t.Fatalf("digest-v3 chain repeat holds %d definitions, want 7 (092..097 minus 096)", len(repeat))
	}
	return repeat, fence
}

// splitContainerImageIdentityV3UpgradeAt515 partitions the upgrade set at
// migration 515 so the choreographed first apply converges the PR2b
// backfill prerequisite between the pre-515 head and the 515/516 tail.
func splitContainerImageIdentityV3UpgradeAt515(t *testing.T, upgrade []Definition) ([]Definition, []Definition) {
	t.Helper()
	for i, definition := range upgrade {
		if definition.Name == "fact_records_domain_family_not_null_not_valid" {
			return upgrade[:i], upgrade[i:]
		}
	}
	t.Fatal("digest-v3 upgrade holds no migration 515, want the 515/516 tail")
	return nil, nil
}

// reapplyContainerImageIdentityV3FenceSeed proves the 096 fence re-applies
// cleanly once writers release: DDL re-runs and the marker-gated reopen
// matches zero rows.
func reapplyContainerImageIdentityV3FenceSeed(t *testing.T, ctx context.Context, exec SQLDB, fence []Definition) {
	t.Helper()
	start := time.Now()
	if err := ApplyDefinitions(ctx, exec, fence); err != nil {
		t.Fatalf("re-apply 096 provenance fence without writers: %v", err)
	}
	if duration := time.Since(start); duration > 2*time.Second {
		t.Fatalf("096 provenance fence re-apply = %s, want <= 2s", duration)
	}
}

func proveContainerImageIdentityV3MigrationLockTimeout(
	t *testing.T, ctx context.Context, exec SQLDB, upgrade []Definition, db *sql.DB,
) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin digest-v3 migration blocker: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE fact_work_items SET updated_at = clock_timestamp() WHERE work_item_id = 'intent:5740-v3-upgrade:1'`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("hold fact_work_items writer lock: %v", err)
	}
	lockErr := ApplyDefinitionsWithLockTimeout(ctx, exec, upgrade, 100*time.Millisecond)
	if lockErr == nil || !strings.Contains(strings.ToLower(lockErr.Error()), "lock timeout") {
		_ = tx.Rollback()
		t.Fatalf("digest-v3 migration under active writer = %v, want bounded lock timeout", lockErr)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("release digest-v3 migration blocker: %v", err)
	}
	var supportStoreExists bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass(format('%I.container_image_identity_support_sets', current_schema())) IS NOT NULL`).Scan(&supportStoreExists); err != nil {
		t.Fatalf("inspect rolled-back support store: %v", err)
	}
	if supportStoreExists {
		t.Fatalf("lock-timed-out digest-v3 migration left a partial support store: %v", lockErr)
	}
}

func applyContainerImageIdentityV3MigrationWithConcurrentScope(
	t *testing.T, ctx context.Context, exec SQLDB, upgrade []Definition, db *sql.DB,
) time.Duration {
	t.Helper()
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin concurrent scope blocker: %v", err)
	}
	if _, err := blocker.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    'repository:5740-v3-before-lock', 'repository', 'git', 'synthetic-5740-v3-before-lock',
    'git', 'synthetic-5740-v3-before-lock', clock_timestamp(), clock_timestamp(), 'active'
);
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES (
    'generation:5740-v3-before-lock', 'repository:5740-v3-before-lock', 'synthetic',
    clock_timestamp(), clock_timestamp(), 'active'
);
UPDATE ingestion_scopes
SET active_generation_id = 'generation:5740-v3-before-lock'
WHERE scope_id = 'repository:5740-v3-before-lock';
`); err != nil {
		_ = blocker.Rollback()
		t.Fatalf("seed pre-lock concurrent scope: %v", err)
	}
	// The seeded rows predate migration 506 (domain_family IS NULL), so
	// the choreographed first apply runs through migration 514; the
	// mandatory Stage 2B PR2b backfill prerequisite converges below
	// before 515/516 apply. The lock choreography is unchanged: every
	// lock the waits observe comes from the pre-515 head.
	upgradeHead, upgradeTail := splitContainerImageIdentityV3UpgradeAt515(t, upgrade)
	errCh := make(chan error, 1)
	start := time.Now()
	go func() { errCh <- ApplyDefinitionsWithLockTimeout(ctx, exec, upgradeHead, 5*time.Second) }()
	waitForContainerImageIdentityV3MigrationLock(t, ctx, db, 1)
	insertErrCh := make(chan error, 1)
	go func() {
		_, insertErr := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    'repository:5740-v3-concurrent', 'repository', 'git', 'synthetic-5740-v3-concurrent',
    'git', 'synthetic-5740-v3-concurrent', clock_timestamp(), clock_timestamp(), 'active'
)`)
		insertErrCh <- insertErr
	}()
	waitForContainerImageIdentityV3MigrationLock(t, ctx, db, 2)
	if err := blocker.Commit(); err != nil {
		t.Fatalf("commit pre-lock concurrent scope: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("apply populated digest-v3 migration: %v", err)
	}
	if err := <-insertErrCh; err != nil {
		t.Fatalf("insert concurrent migration scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE fact_records
		SET domain_family = fact_domain_family(fact_kind)
		WHERE domain_family IS NULL`); err != nil {
		t.Fatalf("PR2b prerequisite backfill UPDATE: %v", err)
	}
	var remainingNulls int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE domain_family IS NULL`).Scan(&remainingNulls); err != nil || remainingNulls != 0 {
		t.Fatalf("remaining NULL domain_family rows = (%d, %v), want (0, nil)", remainingNulls, err)
	}
	if err := ApplyDefinitionsWithLockTimeout(ctx, exec, upgradeTail, 5*time.Second); err != nil {
		t.Fatalf("apply digest-v3 migration tail 515/516: %v", err)
	}
	duration := time.Since(start)
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES (
    'generation:5740-v3-concurrent', 'repository:5740-v3-concurrent', 'synthetic',
    clock_timestamp(), clock_timestamp(), 'active'
);
UPDATE ingestion_scopes
SET active_generation_id = 'generation:5740-v3-concurrent'
WHERE scope_id = 'repository:5740-v3-concurrent';
`); err != nil {
		t.Fatalf("activate post-trigger concurrent scope: %v", err)
	}
	var stateRows, positiveEpochs int
	if err := db.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE activation_epoch > 0)
FROM container_image_identity_scope_state
WHERE scope_id IN ('repository:5740-v3-before-lock', 'repository:5740-v3-concurrent')
`).Scan(&stateRows, &positiveEpochs); err != nil {
		t.Fatalf("count concurrent scope state: %v", err)
	}
	if stateRows != 2 || positiveEpochs != 2 {
		t.Fatalf("pre/post-lock concurrent scope state/epochs = %d/%d, want 2/2", stateRows, positiveEpochs)
	}
	return duration
}

func waitForContainerImageIdentityV3MigrationLock(
	t *testing.T, ctx context.Context, db *sql.DB, wantWaiting int,
) {
	t.Helper()
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int
		if err := db.QueryRowContext(waitCtx, `
SELECT count(*)
FROM pg_locks
WHERE relation = to_regclass(format('%I.ingestion_scopes', current_schema()))
  AND NOT granted
`).Scan(&waiting); err != nil {
			t.Fatalf("inspect migration lock count: %v", err)
		}
		if waiting >= wantWaiting {
			return
		}
		select {
		case <-waitCtx.Done():
			t.Fatalf("wait for %d migration locks: %v", wantWaiting, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func repeatContainerImageIdentityV3MigrationWithWriters(
	t *testing.T, ctx context.Context, exec SQLDB, upgrade []Definition, db *sql.DB,
) time.Duration {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin repeated migration writers: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE fact_work_items
SET updated_at = clock_timestamp()
WHERE work_item_id = 'intent:5740-v3-upgrade:2';
UPDATE ingestion_scopes
SET observed_at = observed_at
WHERE scope_id = 'repository:5740-v3-upgrade';
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload
) VALUES (
    'content:5740-v3-upgrade:uncommitted',
    'repository:5740-v3-upgrade', 'generation:5740-v3-upgrade',
    'content_entity', fact_domain_family('content_entity'), 'content:5740-v3-upgrade:uncommitted',
    'reducer', 'git', 'intent:5740-v3-upgrade:2', clock_timestamp(), clock_timestamp(),
    '{"entity_name":"SyntheticUncommitted"}'::jsonb
);`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("hold repeated migration writers: %v", err)
	}
	start := time.Now()
	if err := ApplyDefinitionsWithLockTimeout(ctx, exec, upgrade, time.Second); err != nil {
		_ = tx.Rollback()
		t.Fatalf("repeat digest-v3 migration with active writers: %v", err)
	}
	duration := time.Since(start)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("release repeated migration writers: %v", err)
	}
	return duration
}

func assertContainerImageIdentityV3MigrationRows(
	t *testing.T, ctx context.Context, db *sql.DB, want int,
) {
	t.Helper()
	var legacyRows, workItems, supportSets, supports, visibleRows int
	if err := db.QueryRowContext(ctx, `
SELECT
    (SELECT count(*) FROM fact_records
     WHERE scope_id = 'repository:5740-v3-upgrade'
       AND generation_id = 'generation:5740-v3-upgrade'
       AND fact_kind = 'reducer_container_image_identity'),
    (SELECT count(*) FROM fact_work_items
     WHERE scope_id = 'repository:5740-v3-upgrade'
       AND generation_id = 'generation:5740-v3-upgrade'),
    (SELECT count(*) FROM container_image_identity_support_sets),
    (SELECT count(*) FROM container_image_identity_supports),
    (SELECT count(*) FROM container_image_identity_current_supports
     WHERE scope_id = 'repository:5740-v3-upgrade')
`).Scan(&legacyRows, &workItems, &supportSets, &supports, &visibleRows); err != nil {
		t.Fatalf("read populated digest-v3 migration rows: %v", err)
	}
	if legacyRows != want || workItems != want || visibleRows != want {
		t.Fatalf("legacy/work/visible rows = %d/%d/%d, want %d/%d/%d", legacyRows, workItems, visibleRows, want, want, want)
	}
	if supportSets != 0 || supports != 0 {
		t.Fatalf("migration eagerly created typed sets/supports = %d/%d, want 0/0", supportSets, supports)
	}
	var activeSetIsNull, constraintValidated bool
	if err := db.QueryRowContext(ctx, `
SELECT
    (SELECT active_set_id IS NULL
     FROM container_image_identity_scope_state
     WHERE scope_id = 'repository:5740-v3-upgrade'),
    (SELECT convalidated
     FROM pg_constraint
     WHERE conrelid = 'fact_work_items'::regclass
       AND conname = 'fact_work_items_container_image_identity_v3_status_check')
`).Scan(&activeSetIsNull, &constraintValidated); err != nil {
		t.Fatalf("read digest-v3 authority/constraint state: %v", err)
	}
	if !activeSetIsNull || !constraintValidated {
		t.Fatalf("active_set_is_null/constraint_validated = %t/%t, want true/true", activeSetIsNull, constraintValidated)
	}
}

func readContainerImageIdentityV3MigrationCatalog(
	t *testing.T, ctx context.Context, db *sql.DB,
) containerImageIdentityV3MigrationCatalog {
	t.Helper()
	var state containerImageIdentityV3MigrationCatalog
	if err := db.QueryRowContext(ctx, `
SELECT
    'container_image_identity_support_sets'::regclass::oid::bigint,
    'container_image_identity_supports'::regclass::oid::bigint,
    'container_image_identity_scope_state'::regclass::oid::bigint,
    'container_image_identity_current_supports'::regclass::oid::bigint,
    (SELECT oid::bigint FROM pg_constraint
     WHERE conrelid = 'fact_work_items'::regclass
       AND conname = 'fact_work_items_container_image_identity_v3_status_check'),
    (SELECT oid::bigint FROM pg_trigger
     WHERE tgrelid = 'ingestion_scopes'::regclass
       AND tgname = 'ingestion_scopes_container_image_identity_state_reset'
       AND NOT tgisinternal),
    (SELECT oid::bigint FROM pg_trigger
     WHERE tgrelid = 'fact_records'::regclass
       AND tgname = 'fact_records_reject_container_image_identity_v2'
       AND NOT tgisinternal),
    (SELECT activation_epoch FROM container_image_identity_scope_state
     WHERE scope_id = 'repository:5740-v3-upgrade')
`).Scan(
		&state.supportSetTableOID,
		&state.supportTableOID,
		&state.stateTableOID,
		&state.viewOID,
		&state.constraintOID,
		&state.resetTriggerOID,
		&state.rejectTriggerOID,
		&state.activationEpoch,
	); err != nil {
		t.Fatalf("read digest-v3 migration catalog: %v", err)
	}
	return state
}
