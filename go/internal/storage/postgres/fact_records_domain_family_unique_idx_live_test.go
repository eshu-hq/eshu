// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// uniqIdxScope seeds the ingestion_scopes + scope_generations parents a
// fact_records row needs, mirroring the #11944 Stage 2B PR1 live proof.
func uniqIdxScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	now := time.Date(2026, 12, 15, 17, 35, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, payload
		) VALUES ($1, 'aws_cloud', 'collector-aws-cloud', $1, 'collector-aws-cloud', $1, $2, $2, 'active', '{}'::jsonb)`,
		scopeID, now,
	); err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
		) VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		genID, scopeID, now,
	); err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

func insertUniqIdxFact(t *testing.T, ctx context.Context, db *sql.DB, factID, scopeID, genID, kind string, domainFamily any) {
	t.Helper()
	now := time.Date(2026, 12, 15, 17, 35, 0, 0, time.UTC)
	_, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ($1, $2, $3, $4, $5, $1, 'collector-aws-cloud', $1, $6, $6, FALSE, '{}'::jsonb)`,
		factID, scopeID, genID, kind, domainFamily, now,
	)
	if err != nil {
		t.Fatalf("insert fact %s (%s/%v): %v", factID, kind, domainFamily, err)
	}
}

// assertUniqIdxFlags pins the boolean half of the pg_index catalog contract
// for migration 511: unique always, valid/ready matching expectation,
// immediate once valid, whole-row (no predicate).
func assertUniqIdxFlags(t *testing.T, name string, unique, valid, ready, immediate, predNull bool, nkeyatts int, wantValid bool) {
	t.Helper()
	if !unique || valid != wantValid || ready != wantValid || (wantValid && !immediate) || !predNull {
		t.Fatalf("index %s flags = (unique=%v valid=%v ready=%v immediate=%v predNull=%v), want (true %v %v immediate-when-valid true)",
			name, unique, valid, ready, immediate, predNull, wantValid, wantValid)
	}
	if wantValid && nkeyatts != 2 {
		t.Fatalf("index %s nkeyatts = %d, want 2", name, nkeyatts)
	}
}

// assertUniqIdxState pins the pg_index/pg_class catalog contract for
// migration 511: unique, valid, ready, immediate, whole-row (no predicate),
// two key columns in (domain_family, fact_id) order.
func assertUniqIdxState(t *testing.T, ctx context.Context, db *sql.DB, wantValid bool) {
	t.Helper()
	const name = "fact_records_domain_family_fact_id_uniq"
	var (
		unique, valid, ready, immediate bool
		predNull                        bool
		nkeyatts                        int
		definition                      sql.NullString
	)
	// The poisoned stand-in that simulates an interrupted build is an
	// expression index (its indkey holds zeros, so no plain columns
	// resolve and the aggregate scans NULL); pin key shape only on the
	// valid production index.
	var keycols sql.NullString
	if err := db.QueryRowContext(ctx, `
		SELECT i.indisunique, i.indisvalid, i.indisready, i.indimmediate,
			(i.indpred IS NULL), i.indnkeyatts, pg_get_indexdef(c.oid),
			(SELECT string_agg(a.attname, ',' ORDER BY k.ord)
			   FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
			   JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = $1
		  AND n.nspname = current_schema()
		  AND i.indrelid = 'fact_records'::regclass`, name,
	).Scan(&unique, &valid, &ready, &immediate, &predNull, &nkeyatts, &definition, &keycols); err != nil {
		t.Fatalf("inspect pg_index for %s: %v", name, err)
	}
	assertUniqIdxFlags(t, name, unique, valid, ready, immediate, predNull, nkeyatts, wantValid)
	if !wantValid {
		return
	}
	if keycols.String != "domain_family,fact_id" {
		t.Fatalf("index %s key columns = %q, want %q", name, keycols.String, "domain_family,fact_id")
	}
	if !strings.Contains(definition.String, "UNIQUE INDEX") || !strings.Contains(definition.String, "(domain_family, fact_id)") {
		t.Fatalf("index %s definition = %q, want UNIQUE over (domain_family, fact_id)", name, definition.String)
	}
}

// assertFactRecordsPkey pins that migration 511 leaves the pre-existing
// primary key untouched: fact_records_pkey is still the primary key with
// sole key column fact_id, scoped to the isolated schema and table.
func assertFactRecordsPkey(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var indisprimary bool
	var keycols sql.NullString
	if err := db.QueryRowContext(ctx, `
		SELECT i.indisprimary,
			(SELECT string_agg(a.attname, ',' ORDER BY k.ord)
			   FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
			   JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = 'fact_records_pkey'
		  AND n.nspname = current_schema()
		  AND i.indrelid = 'fact_records'::regclass`,
	).Scan(&indisprimary, &keycols); err != nil {
		t.Fatalf("inspect pg_index for fact_records_pkey: %v", err)
	}
	if !indisprimary {
		t.Fatalf("fact_records_pkey indisprimary = %v, want true", indisprimary)
	}
	if keycols.String != "fact_id" {
		t.Fatalf("fact_records_pkey key columns = %q, want %q", keycols.String, "fact_id")
	}
}

// TestFactRecordsDomainFamilyUniqIdxApplyAndRecoverLive proves #11944 Stage
// 2B PR3a migration 511 on live PostgreSQL 18: the composite unique index
// applies and reapplies idempotently, a simulated invalid build is cleaned
// up and rebuilt validly by ApplyBootstrap, the index arbiter-proves the
// PR3b ON CONFLICT (domain_family, fact_id) shape on a non-NULL row, and a
// paired negative proof shows that same upsert shape against a residual
// (NULL, fact_id) row falls through to fact_records_pkey with 23505 -- so
// the PR3b writer cutover must wait for backfill convergence plus 513/514
// NOT NULL.
func TestFactRecordsDomainFamilyUniqIdxApplyAndRecoverLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

	assertUniqIdxState(t, ctx, db, true)
	assertFactRecordsPkey(t, ctx, db)

	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("re-apply bootstrap (idempotency): %v", err)
	}
	assertUniqIdxState(t, ctx, db, true)
	assertFactRecordsPkey(t, ctx, db)

	const scopeID = "aws-collector://domain-family-511-live"
	const genID = "generation:domain-family-511-live"
	uniqIdxScope(t, ctx, db, scopeID, genID)
	insertUniqIdxFact(t, ctx, db, "dfuniq-null-1", scopeID, genID, "file", nil)
	insertUniqIdxFact(t, ctx, db, "dfuniq-code-1", scopeID, genID, "file", "code")
	insertUniqIdxFact(t, ctx, db, "dfuniq-poison", scopeID, genID, "file", "code")

	if _, err := db.ExecContext(ctx, `DROP INDEX fact_records_domain_family_fact_id_uniq`); err != nil {
		t.Fatalf("drop index before interrupted-build proof: %v", err)
	}
	// Deterministic failed concurrent build: integer division by zero on
	// the poison row (other rows divide evenly), leaving an INVALID index
	// entry the way an interrupted production build would.
	if _, err := db.ExecContext(ctx, `
		CREATE UNIQUE INDEX CONCURRENTLY fact_records_domain_family_fact_id_uniq
		ON fact_records (((CASE WHEN fact_id = 'dfuniq-poison' THEN 1 ELSE 0 END) /
			(CASE WHEN fact_id = 'dfuniq-poison' THEN 0 ELSE 1 END)))`); err == nil {
		t.Fatal("poisoned concurrent build unexpectedly succeeded, want a deterministic failure leaving an INVALID index")
	}
	assertUniqIdxState(t, ctx, db, false)

	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("recover invalid index through actual bootstrap: %v", err)
	}
	assertUniqIdxState(t, ctx, db, true)
	assertFactRecordsPkey(t, ctx, db)

	// PR3b arbiter proof: the target upsert shape resolves against the new
	// index instead of erroring on a missing arbiter.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ('dfuniq-code-1', $1, $2, 'file', 'code',
			'dfuniq-code-1', 'collector-aws-cloud', 'dfuniq-code-1',
			clock_timestamp(), clock_timestamp(), FALSE, '{}'::jsonb)
		ON CONFLICT (domain_family, fact_id) DO NOTHING`,
		scopeID, genID,
	); err != nil {
		t.Fatalf("ON CONFLICT (domain_family, fact_id) DO NOTHING: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_records WHERE fact_id = 'dfuniq-code-1'`).Scan(&count); err != nil {
		t.Fatalf("count conflicting row: %v", err)
	}
	if count != 1 {
		t.Fatalf("conflicting row count = %d, want 1 (DO NOTHING must not duplicate)", count)
	}

	// Paired negative contract proof: the same PR3b upsert shape against
	// the residual (NULL, 'dfuniq-null-1') row cannot arbitrate on
	// (domain_family, fact_id) -- ('code', 'dfuniq-null-1') misses
	// (NULL, 'dfuniq-null-1') even under NULLS NOT DISTINCT -- and falls
	// through to the heap insert, colliding on fact_records_pkey (23505).
	// This is why the PR3b writer cutover is sequenced after backfill
	// convergence (0 NULL rows) plus 513/514 NOT NULL.
	_, nullUpsertErr := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ('dfuniq-null-1', $1, $2, 'file', 'code',
			'dfuniq-null-1', 'collector-aws-cloud', 'dfuniq-null-1',
			clock_timestamp(), clock_timestamp(), FALSE, '{}'::jsonb)
		ON CONFLICT (domain_family, fact_id) DO NOTHING`,
		scopeID, genID,
	)
	nullPgErr := requireSQLState(t, nullUpsertErr, "23505", "ON CONFLICT (domain_family, fact_id) vs residual NULL row")
	if nullPgErr.ConstraintName != "fact_records_pkey" {
		t.Fatalf("residual-NULL upsert ConstraintName = %q, want fact_records_pkey", nullPgErr.ConstraintName)
	}
}

// TestFactRecordsDomainFamilyValidateConstraintLive proves #11944 Stage 2B
// PR3a migration 512 on live PostgreSQL 18: the bootstrap-validated
// constraint is dropped and re-added NOT VALID, then VALIDATE CONSTRAINT
// succeeds with a residual NULL-domain_family row present; re-executing
// 512 and re-applying the full bootstrap stay idempotent with the
// constraint validated, NULL rows still insert, matching pairs insert,
// and mismatched pairs fail closed with 23514 on both INSERT and UPDATE.
func TestFactRecordsDomainFamilyValidateConstraintLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

	readConvalidated := func() bool {
		t.Helper()
		var convalidated bool
		if err := db.QueryRowContext(ctx, `
			SELECT convalidated FROM pg_constraint
			WHERE conrelid = 'fact_records'::regclass
			  AND conname = 'fact_records_domain_family_matches_kind_chk'`,
		).Scan(&convalidated); err != nil {
			t.Fatalf("inspect pg_constraint for fact_records_domain_family_matches_kind_chk: %v", err)
		}
		return convalidated
	}
	if !readConvalidated() {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after migration 512")
	}

	const scopeID = "aws-collector://domain-family-512-live"
	const genID = "generation:domain-family-512-live"
	uniqIdxScope(t, ctx, db, scopeID, genID)

	// Residual NULL row (old-binary / not-yet-backfilled shape) inserts.
	insertUniqIdxFact(t, ctx, db, "dfval-null-1", scopeID, genID, "file", nil)
	// Matching pair inserts.
	insertUniqIdxFact(t, ctx, db, "dfval-code-1", scopeID, genID, "file", "code")

	// Reset the constraint to NOT VALID the way a pre-512 database looks,
	// then prove 512 validates cleanly with the residual NULL row present.
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records DROP CONSTRAINT fact_records_domain_family_matches_kind_chk`); err != nil {
		t.Fatalf("drop constraint before NOT VALID re-add: %v", err)
	}
	if _, err := db.ExecContext(ctx, postgres.MigrationSQL("fact_records_domain_family_additive")); err != nil {
		t.Fatalf("re-add constraint NOT VALID via migration 506: %v", err)
	}
	if readConvalidated() {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = true, want false after NOT VALID re-add")
	}
	if _, err := db.ExecContext(ctx, postgres.MigrationSQL("fact_records_domain_family_matches_kind_validate")); err != nil {
		t.Fatalf("VALIDATE CONSTRAINT with residual NULL row present: %v", err)
	}
	if !readConvalidated() {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after migration 512 with NULL row present")
	}

	// Migration 512 stays idempotent: re-execute its SQL a second time,
	// then re-run the full bootstrap, both with zero error and the
	// constraint still validated.
	if _, err := db.ExecContext(ctx, postgres.MigrationSQL("fact_records_domain_family_matches_kind_validate")); err != nil {
		t.Fatalf("re-execute migration 512 SQL (idempotency): %v", err)
	}
	if !readConvalidated() {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after second 512 execution")
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("re-apply bootstrap (512 idempotency): %v", err)
	}
	if !readConvalidated() {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after bootstrap re-apply")
	}

	// Mismatched pair fails closed on INSERT with 23514.
	now := time.Date(2026, 12, 15, 17, 35, 0, 0, time.UTC)
	_, mismatchErr := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ('dfval-bad-1', $1, $2, 'file', 'documentation',
			'dfval-bad-1', 'collector-aws-cloud', 'dfval-bad-1', $3, $3, FALSE, '{}'::jsonb)`,
		scopeID, genID, now,
	)
	requireSQLState(t, mismatchErr, "23514", "mismatched (file, documentation) insert")

	// Mismatched pair fails closed on UPDATE with 23514.
	_, updateErr := db.ExecContext(ctx,
		`UPDATE fact_records SET domain_family = 'documentation' WHERE fact_id = 'dfval-code-1'`)
	requireSQLState(t, updateErr, "23514", "mismatched (file -> documentation) update")

	// Matching UPDATE still succeeds.
	if _, err := db.ExecContext(ctx,
		`UPDATE fact_records SET domain_family = 'code' WHERE fact_id = 'dfval-null-1'`); err != nil {
		t.Fatalf("matching NULL -> code update: %v", err)
	}
}
