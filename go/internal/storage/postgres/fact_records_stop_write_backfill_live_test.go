// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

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
