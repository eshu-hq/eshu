// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestFactRecordsStopWriteTriggersAllowDomainFamilyBackfillLive proves
// migration 523b (#12940) on the pre-524 heap a populated mid-backfill
// database runs: nullable domain_family, 515/516/517/517b deferred by the real
// bootstrap loop, and the 358/092/513 stop-write and 338/139 dirty-mark
// triggers active. Before 523b the direct domain_family backfill UPDATE stalls
// with SQLSTATE 55000 (the failure seen in the QA environment) and an unblocked
// row update dirty-marks its read model. The real ApplyBootstrap then applies
// 523b before 524 refuses, and the direct bulk UPDATE converges with zero dirty
// marks while every INSERT and every non-backfill UPDATE still raises or marks
// as shipped.
func TestFactRecordsStopWriteTriggersAllowDomainFamilyBackfillLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	db := openStopWriteBackfillSchema(t, ctx, "heap")
	exec := SQLDB{DB: db}

	prefix, rest, m523b := splitStopWriteBootstrap(t, ctx, exec)
	applyStopWriteDefinitions(t, ctx, exec, prefix, "bootstrap through 514")
	seedStopWriteBlockingState(t, ctx, db)
	seedStopWriteFactRows(t, ctx, db, true)
	// The production loop defers 515/516/517/517b while NULL rows remain.
	applyStopWriteDefinitions(t, ctx, exec, rest, "bootstrap 515..523 with deferral, without 523b")
	var relkind string
	var notNull, shadow bool
	if err := db.QueryRowContext(ctx, `
SELECT (SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass),
       EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'fact_records'::regclass AND conname = 'fact_records_domain_family_not_null'),
       to_regclass(format('%I.fact_records_partition_shadow', current_schema())) IS NOT NULL`).Scan(&relkind, &notNull, &shadow); err != nil {
		t.Fatalf("read mid-backfill schema shape: %v", err)
	}
	if relkind != "r" || notNull || shadow {
		t.Fatalf("mid-backfill shape = relkind %q not_null %t shadow %t, want heap with 515 and 517 deferred", relkind, notNull, shadow)
	}
	// 517b is deferred, so these five are every fact_records row trigger
	// function: 523b must cover all of them.
	requireStopWriteTriggerFunctions(t, ctx, db, stopWriteFunctionNames)
	clearStopWriteDirtyMarks(t, ctx, db)
	before := readStopWriteRowContent(t, ctx, db)
	attributes := readStopWriteFunctionAttributes(t, ctx, db)

	proveStopWriteBackfillRejectedBefore523b(t, ctx, db)
	proveStopWriteDirtyMarksBefore523b(t, ctx, db)
	clearStopWriteDirtyMarks(t, ctx, db)

	// The real bootstrap applies 523b, then 524 refuses (shadow absent).
	err := ApplyBootstrap(ctx, exec)
	if err == nil || !strings.Contains(err.Error(), "fact_records_partition_cutover") {
		t.Fatalf("ApplyBootstrap on the mid-backfill database = %v, want 524 (fact_records_partition_cutover) to refuse", err)
	}
	requireStopWriteReceipts(t, ctx, db, m523b)
	columns := readStopWriteColumns(t, ctx, db)
	requireStopWriteFunctionsCoverColumnsFor(t, ctx, db, columns, stopWriteFunctionNames)
	if got := readStopWriteFunctionAttributes(t, ctx, db); got != attributes {
		t.Fatalf("523b changed function attributes:\nbefore %s\nafter  %s", attributes, got)
	}
	requireStopWriteFunctionHardeningFor(t, ctx, db, []string{stopWriteSupportsFunction, stopWriteManifestFunction})
	proveStopWriteFailClosedOnNullRows(t, ctx, db, columns)
	proveStopWriteBackfillTakesNoAdvisoryLock(t, ctx, db)
	proveStopWriteDirtyMarksAfter523b(t, ctx, db)
	requireStopWriteDirtyMarks(t, ctx, db, "before the backfill pass", 0, 0)

	res, err := db.ExecContext(ctx, `UPDATE fact_records SET domain_family = fact_domain_family(fact_kind) WHERE domain_family IS NULL`)
	if err != nil {
		t.Fatalf("direct SQL backfill after 523b: %v", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 7 {
		t.Fatalf("direct SQL backfill RowsAffected = (%d, %v), want (7, nil)", n, err)
	}
	requireStopWriteDirtyMarks(t, ctx, db, "after the backfill pass", 0, 0)
	var nullRows, wrongFamily int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE domain_family IS NULL),
       count(*) FILTER (WHERE domain_family IS DISTINCT FROM fact_domain_family(fact_kind))
FROM fact_records`).Scan(&nullRows, &wrongFamily); err != nil || nullRows != 0 || wrongFamily != 0 {
		t.Fatalf("after backfill null=%d wrong_family=%d err=%v, want 0 and 0", nullRows, wrongFamily, err)
	}
	if after := readStopWriteRowContent(t, ctx, db); after != before {
		t.Fatalf("backfill changed non-domain_family content:\nbefore %s\nafter  %s", before, after)
	}
	proveStopWriteFailClosedOnBackfilledRows(t, ctx, db, "fact_id")

	// Re-applying 523b is a no-op that keeps the guards and the attributes.
	applyStopWriteDefinitions(t, ctx, exec, []Definition{m523b}, "migration 523b re-apply")
	requireStopWriteFunctionsCoverColumnsFor(t, ctx, db, columns, stopWriteFunctionNames)
	if got := readStopWriteFunctionAttributes(t, ctx, db); got != attributes {
		t.Fatalf("523b re-apply changed function attributes:\nbefore %s\nafter  %s", attributes, got)
	}
}

// TestFactRecordsStopWriteTriggersFailClosedAfterPartitionCutoverLive proves
// the post-524 shape on a full bootstrap: fact_records is partitioned with
// domain_family NOT NULL, so the 523b guard never passes and every INSERT and
// UPDATE of a guarded row still raises the shipped error.
func TestFactRecordsStopWriteTriggersFailClosedAfterPartitionCutoverLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	db := openStopWriteBackfillSchema(t, ctx, "part")
	exec := SQLDB{DB: db}
	if err := ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("apply full bootstrap: %v", err)
	}
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil || relkind != "p" {
		t.Fatalf("fact_records relkind = (%q, %v), want partitioned 'p'", relkind, err)
	}
	// 524 drops 517b's delta capture trigger and replays the other row
	// triggers onto the partitioned parent; 545 then drops the 338 dirty
	// triggers and their function, leaving the four surviving functions.
	requireStopWriteTriggerFunctions(t, ctx, db, stopWriteFunctionNamesAfter545)
	columns := readStopWriteColumns(t, ctx, db)
	requireStopWriteFunctionsCoverColumnsFor(t, ctx, db, columns, stopWriteFunctionNamesAfter545)
	requireStopWriteFunctionHardeningFor(t, ctx, db, []string{stopWriteManifestFunction})
	seedStopWriteBlockingState(t, ctx, db)
	seedStopWriteFactRows(t, ctx, db, false)
	proveStopWriteFailClosedOnBackfilledRows(t, ctx, db, "domain_family, fact_id")
}

// requireStopWriteReceipts requires the ledger to hold 523b's full receipt
// with its shipped checksum and no 524 receipt.
func requireStopWriteReceipts(t *testing.T, ctx context.Context, db *sql.DB, m523b Definition) {
	t.Helper()
	var has523b, has524 bool
	if err := db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM eshu_schema_migrations WHERE path = $1 AND variant = 'full' AND checksum_sha256 = $2),
       EXISTS (SELECT 1 FROM eshu_schema_migrations WHERE path = $3)`,
		m523b.Path, migrationChecksum(m523b.SQL), factRecordsPartitionCutoverMigrationPath).Scan(&has523b, &has524); err != nil {
		t.Fatalf("read migration receipts: %v", err)
	}
	if !has523b || has524 {
		t.Fatalf("receipts = (523b %t, 524 %t), want 523b recorded and 524 not", has523b, has524)
	}
}

// proveStopWriteDirtyMarksBefore523b reproduces the two dirty-mark defects:
// the backfill UPDATE of a manifest dependency or registry row marks its
// scope through 139's function, and once 358 lets a finding row through,
// 338's function marks the finding's scope.
func proveStopWriteDirtyMarksBefore523b(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, row := range []string{stopWriteManifestRow, stopWriteRegistryRow} {
		if supports, manifest := probeStopWriteDirtyMarks(t, ctx, db, "pre-523b backfill of "+row, false, stopWriteBackfillRowSQL, row); supports != 0 || manifest != 1 {
			t.Fatalf("pre-523b backfill of %s marks (supports %d, manifest %d), want (0, 1)", row, supports, manifest)
		}
	}
	if supports, manifest := probeStopWriteDirtyMarks(t, ctx, db, "pre-523b backfill of the finding past 358", true, stopWriteBackfillRowSQL, stopWriteFindingRow); supports != 1 || manifest != 0 {
		t.Fatalf("pre-523b backfill of the finding past 358 marks (supports %d, manifest %d), want (1, 0)", supports, manifest)
	}
}

// proveStopWriteDirtyMarksAfter523b requires the backfill UPDATE of each
// marked row to leave no mark, while a payload change of the same rows (the
// sensitivity control) still marks exactly as shipped.
func proveStopWriteDirtyMarksAfter523b(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	const payloadChange = `UPDATE fact_records SET domain_family = fact_domain_family(fact_kind), payload = payload || '{"eshu_12940":true}'::jsonb WHERE fact_id = $1`
	for _, c := range []struct {
		row                string
		disableFindingStop bool
		supports, manifest int
	}{
		{stopWriteManifestRow, false, 0, 1},
		{stopWriteRegistryRow, false, 0, 1},
		{stopWriteFindingRow, true, 1, 0},
	} {
		if supports, manifest := probeStopWriteDirtyMarks(t, ctx, db, "523b backfill of "+c.row, c.disableFindingStop, stopWriteBackfillRowSQL, c.row); supports != 0 || manifest != 0 {
			t.Fatalf("523b backfill of %s marks (supports %d, manifest %d), want (0, 0)", c.row, supports, manifest)
		}
		if supports, manifest := probeStopWriteDirtyMarks(t, ctx, db, "payload change of "+c.row, c.disableFindingStop, payloadChange, c.row); supports != c.supports || manifest != c.manifest {
			t.Fatalf("backfill plus payload change of %s marks (supports %d, manifest %d), want (%d, %d)", c.row, supports, manifest, c.supports, c.manifest)
		}
	}
}

// readStopWriteRowContent returns every seeded row without domain_family, in
// fact_id order, to prove the backfill changed nothing else.
func readStopWriteRowContent(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var content string
	if err := db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(f) - 'domain_family' ORDER BY fact_id)::text FROM fact_records AS f`).Scan(&content); err != nil {
		t.Fatalf("read fact_records content: %v", err)
	}
	return content
}

func proveStopWriteBackfillRejectedBefore523b(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, c := range []struct{ row, message, constraint string }{
		{stopWriteFindingRow, stopWriteFindingMessage, stopWriteFindingConstraint},
		{stopWriteV2Row, stopWriteV2Message, ""},
		{stopWriteLegacyRow, stopWriteLegacyMessage, ""},
	} {
		err := mustAttemptStopWrite(t, ctx, db, fmt.Sprintf("pre-523b backfill of %s", c.row), sql.LevelReadCommitted, stopWriteBackfillRowSQL, c.row).err
		requireStopWriteRejected(t, "pre-523b backfill of "+c.row, err, "55000", c.message, c.constraint)
	}
	err := mustAttemptStopWrite(t, ctx, db, "pre-523b repeatable-read backfill", sql.LevelRepeatableRead, stopWriteBackfillRowSQL, stopWriteLegacyRow).err
	requireStopWriteRejected(t, "pre-523b repeatable-read backfill of the legacy row", err, "P0001", stopWriteIsolationMsg, "")
	// A full-table domain_family-only UPDATE stalls with SQLSTATE 55000 and leaves every row NULL.
	if _, err := db.ExecContext(ctx, `UPDATE fact_records SET domain_family = fact_domain_family(fact_kind) WHERE domain_family IS NULL`); err == nil {
		t.Fatal("pre-523b bulk backfill UPDATE succeeded, want the SQLSTATE 55000 stall")
	} else {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
			t.Fatalf("pre-523b bulk backfill UPDATE error = %v, want SQLSTATE 55000", err)
		}
	}
	var nullRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE domain_family IS NULL`).Scan(&nullRows); err != nil || nullRows != 7 {
		t.Fatalf("NULL rows after the stalled UPDATE = (%d, %v), want (7, nil)", nullRows, err)
	}
}

// stopWriteGuardedRow names one seeded row, the shipped raise its trigger
// gives, and the columns its shipped function looks up: changing a lookup
// column moves the row out of the blocking state (and into a foreign-key
// failure), so for those the proof requires only that the write is refused.
type stopWriteGuardedRow struct {
	id, message, constraint string
	lookup                  map[string]bool
}

var stopWriteGuardedRows = []stopWriteGuardedRow{
	{stopWriteFindingRow, stopWriteFindingMessage, stopWriteFindingConstraint, map[string]bool{}},
	{stopWriteV2Row, stopWriteV2Message, "", map[string]bool{"scope_id": true}},
	{stopWriteLegacyRow, stopWriteLegacyMessage, "", map[string]bool{"scope_id": true, "generation_id": true}},
}

func proveStopWriteFailClosedOnNullRows(t *testing.T, ctx context.Context, db *sql.DB, columns []stopWriteColumn) {
	t.Helper()
	for _, row := range stopWriteGuardedRows {
		for _, column := range columns {
			// domain_family is the backfill itself; fact_kind leaves the
			// triggers' WHEN clause, so no trigger fires (unchanged by 523b).
			if column.name == "domain_family" || column.name == "fact_kind" {
				continue
			}
			query := fmt.Sprintf(`UPDATE fact_records SET domain_family = fact_domain_family(fact_kind), %s = %s WHERE fact_id = $1`, quoteSQLIdentifier(column.name), column.change)
			err := mustAttemptStopWrite(t, ctx, db, fmt.Sprintf("%s + %s", row.id, column.name), sql.LevelReadCommitted, query, row.id).err
			desc := fmt.Sprintf("backfill of %s that also changes %s", row.id, column.name)
			if row.lookup[column.name] {
				if err == nil {
					t.Fatalf("%s succeeded, want it refused", desc)
				}
				continue
			}
			requireStopWriteRejected(t, desc, err, "55000", row.message, row.constraint)
		}
	}
	// A backfill that also turns an unguarded row into a finding is a content
	// change: 358's BEFORE trigger fires on the new kind and refuses it.
	err0 := mustAttemptStopWrite(t, ctx, db, "plain row turned into a finding", sql.LevelReadCommitted, `UPDATE fact_records SET fact_kind = 'reducer_supply_chain_impact_finding', domain_family = 'reducer_derived' WHERE fact_id = $1`, stopWritePlainRow).err
	requireStopWriteRejected(t, "backfill of the plain row that changes fact_kind to a finding", err0, "55000", stopWriteFindingMessage, stopWriteFindingConstraint)
	// The guard is no way to write a wrong family: 512's CHECK still refuses.
	err := mustAttemptStopWrite(t, ctx, db, "wrong-family backfill", sql.LevelReadCommitted, `UPDATE fact_records SET domain_family = 'code' WHERE fact_id = $1`, stopWriteFindingRow).err
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "fact_records_domain_family_matches_kind_chk" {
		t.Fatalf("wrong-family backfill error = %v, want 23514 on fact_records_domain_family_matches_kind_chk", err)
	}
	proveStopWriteInsertsRejected(t, ctx, db, "pre-524")
}

// proveStopWriteBackfillTakesNoAdvisoryLock runs the backfill of the 513 row
// under REPEATABLE READ: it passes and holds no advisory lock, while the
// unguarded control row's payload UPDATE takes 513's lock (probe sensitivity).
func proveStopWriteBackfillTakesNoAdvisoryLock(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, row := range []string{stopWriteFindingRow, stopWriteV2Row, stopWriteLegacyRow} {
		attempt := mustAttemptStopWrite(t, ctx, db, "repeatable-read backfill of "+row, sql.LevelRepeatableRead, stopWriteBackfillRowSQL, row)
		if attempt.err != nil || attempt.locks != 0 {
			t.Fatalf("repeatable-read backfill of %s = (err %v, advisory locks %d), want success with 0 locks", row, attempt.err, attempt.locks)
		}
	}
	attempt := mustAttemptStopWrite(t, ctx, db, "control payload UPDATE", sql.LevelReadCommitted, `UPDATE fact_records SET payload = payload || '{"eshu_12940":true}'::jsonb WHERE fact_id = $1`, stopWriteControlRow)
	if attempt.err != nil || attempt.locks != 1 {
		t.Fatalf("control payload UPDATE = (err %v, advisory locks %d), want success with 513's 1 lock", attempt.err, attempt.locks)
	}
}

// proveStopWriteFailClosedOnBackfilledRows covers rows whose domain_family is
// already set: a no-op family write, a content change, and an upsert on the
// shape's real conflict arbiter (fact_id before 524, (domain_family,
// fact_id) after), which the BEFORE INSERT trigger refuses first.
func proveStopWriteFailClosedOnBackfilledRows(t *testing.T, ctx context.Context, db *sql.DB, arbiter string) {
	t.Helper()
	for _, row := range stopWriteGuardedRows {
		for desc, query := range map[string]string{
			"same-family write": `UPDATE fact_records SET domain_family = domain_family WHERE fact_id = $1`,
			"payload change":    `UPDATE fact_records SET payload = payload || '{"eshu_12940":true}'::jsonb WHERE fact_id = $1`,
		} {
			err := mustAttemptStopWrite(t, ctx, db, fmt.Sprintf("%s of %s", desc, row.id), sql.LevelReadCommitted, query, row.id).err
			requireStopWriteRejected(t, desc+" of backfilled "+row.id, err, "55000", row.message, row.constraint)
		}
	}
	err := mustAttemptStopWrite(t, ctx, db, "finding upsert", sql.LevelReadCommitted, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at)
SELECT fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at
FROM fact_records WHERE fact_id = $1
ON CONFLICT (`+arbiter+`) DO UPDATE SET domain_family = EXCLUDED.domain_family`, stopWriteFindingRow).err
	requireStopWriteRejected(t, "finding upsert on ("+arbiter+")", err, "55000", stopWriteFindingMessage, stopWriteFindingConstraint)
	proveStopWriteInsertsRejected(t, ctx, db, "backfilled")
}

// proveStopWriteInsertsRejected inserts a fresh row of each guarded kind into
// its blocking scope; every one must raise the shipped error.
func proveStopWriteInsertsRejected(t *testing.T, ctx context.Context, db *sql.DB, phase string) {
	t.Helper()
	for _, c := range []struct{ scope, generation, kind, payload, message, constraint string }{
		{stopWriteScopeC, stopWriteGenerationC, "reducer_supply_chain_impact_finding", `{}`, stopWriteFindingMessage, stopWriteFindingConstraint},
		{stopWriteScopeA, stopWriteGenerationA, "reducer_container_image_identity", `{"identity_format":"image_ref_v2"}`, stopWriteV2Message, ""},
		{stopWriteScopeB, stopWriteGenerationB, "reducer_container_image_identity", `{"outcome":"tag_resolved"}`, stopWriteLegacyMessage, ""},
	} {
		err := mustAttemptStopWrite(t, ctx, db, fmt.Sprintf("%s insert of %s", phase, c.kind), sql.LevelReadCommitted, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('12940:insert:' || $3, $1, $2, $3, fact_domain_family($3), 'k', 'git', 'k', now(), now(), $4::jsonb)`, c.scope, c.generation, c.kind, c.payload).err
		requireStopWriteRejected(t, phase+" INSERT into "+c.scope+" of "+c.kind, err, "55000", c.message, c.constraint)
	}
}
