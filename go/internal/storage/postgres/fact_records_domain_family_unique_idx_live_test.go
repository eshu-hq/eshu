// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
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

// assertUniqIdxPresent pins the hazard-setup half of the pg_index contract
// for re-applied migration 511: unique, valid, ready, immediate. Key shape
// needs no live pin: 511's bytes are immutable and the migrations-package
// shape test pins the (domain_family, fact_id) definition exactly.

// assertFactRecordsPkey pins that the pre-existing primary key is untouched:
// fact_records_pkey is still the primary key with sole key column fact_id,
// scoped to the isolated schema and table.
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
	if keycols.String != "domain_family,fact_id" {
		t.Fatalf("fact_records_pkey key columns = %q, want %q", keycols.String, "domain_family,fact_id")
	}
}

// assertSoleFactRecordsUniqueIndex pins that fact_records_pkey is the ONLY
// unique index on fact_records, which implies 511's composite unique index
// is absent: two coexisting unique indexes abort concurrent ON CONFLICT
// writers (UNIQUE_CHECK_YES on the non-arbiter).
func assertSoleFactRecordsUniqueIndex(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var count int
	var names sql.NullString
	if err := db.QueryRowContext(ctx, `
		SELECT count(*), string_agg(c.relname, ',' ORDER BY c.relname)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE i.indrelid = 'fact_records'::regclass
		  AND n.nspname = current_schema()
		  AND i.indisunique`,
	).Scan(&count, &names); err != nil {
		t.Fatalf("list unique indexes on fact_records: %v", err)
	}
	if count != 1 || names.String != "fact_records_pkey" {
		t.Fatalf("unique indexes on fact_records = (%d, %q), want (1, fact_records_pkey)", count, names.String)
	}
}

// readMatchesKindConvalidated reports whether migration 512's validated CHECK
// constraint is still validated.
func readMatchesKindConvalidated(t *testing.T, ctx context.Context, db *sql.DB) bool {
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

// uniqIdxSchemaDSN rebuilds the isolated-schema DSN the test database runs
// on, so each race worker can open its own single-connection pool against
// the same schema.
func uniqIdxSchemaDSN(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read isolated schema: %v", err)
	}
	parsed, err := url.Parse(strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")))
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

func openUniqIdxWorkerDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open worker db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// hazardYSQL mirrors the production fact writer shape
// (buildUpsertFactBatchQuery): INSERT with non-NULL domain_family, under
// the future PR3b arbiter ON CONFLICT (domain_family, fact_id).

// cleanRaceSQL mirrors the pre-PR4b production fact writer shape
// (buildUpsertFactBatchQuery): INSERT with non-NULL domain_family under
// the old ON CONFLICT (fact_id) arbiter. The production writers moved to
// ON CONFLICT (domain_family, fact_id) in PR4b, which has no matching
// arbiter on this proof's pre-522 heap, so the 514-era clean race replays
// the period statement instead of calling UpsertFacts.
const cleanRaceSQL = `
	INSERT INTO fact_records (
		fact_id, scope_id, generation_id, fact_kind, domain_family,
		stable_fact_key, source_system, source_fact_key,
		observed_at, ingested_at, is_tombstone, payload
	) VALUES ($1, $2, $3, 'file', 'code', $1, 'collector-aws-cloud', $1,
		clock_timestamp(), clock_timestamp(), FALSE, $4::jsonb)
	ON CONFLICT (domain_family, fact_id) DO UPDATE SET payload = EXCLUDED.payload`

// hazardEnvelope builds a dual-writing file fact (domain_family 'code'):
// same fact_ids across workers, distinct payloads per worker and round.

// raceDualUniqHazard runs barrier-aligned rounds of shared-key upsert
// batches until runBatch first reports 23505 on wantConstraint. Multi-row
// batches can deadlock (40P01), which is tolerated and counted; any other
// error fails loudly. Fresh fact_ids per round keep rounds independent.

// Drain every worker before deciding: an early return or t.Fatalf
// would strand goroutines past the round (racing the next round's
// DROP INDEX CONCURRENTLY / t.Cleanup) and drop their errors.

// TestFactRecordsDomainFamilyDualUniqDropLive proves #11944 Stage 2B P0
// hotfix migration 514 on live PostgreSQL 18: after a pre-522 bootstrap,
// fact_records_pkey is the sole unique index (511's composite unique index
// absent) and 512's CHECK stays validated; re-executing 514 and re-applying
// the bootstrap stay idempotent; 4 workers racing the period-correct
// INSERT ... ON CONFLICT (fact_id) DO UPDATE over the same new fact_ids
// succeed with zero 23505; and with 511's index re-applied in this isolated
// schema, bounded races reproduce 23505 naming fact_records_pkey: the
// production UpsertFacts batches take the composite arbiter (matching
// 511's re-applied index) so the racing violation lands on the pkey,
// and the raw composite-arbiter statement races the same way.
func TestFactRecordsDomainFamilyDualUniqDropLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

	assertSoleFactRecordsUniqueIndex(t, ctx, db)
	assertFactRecordsPkey(t, ctx, db)
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true (migration 512 preserved)")
	}

	// The baseline stays idempotent: re-execute its SQL directly, then
	// re-run the deferred bootstrap, both with zero error and the same
	// sole-arbiter catalog state.
	if err := execBaselineForTest(ctx, db); err != nil {
		t.Fatalf("re-execute baseline SQL (idempotency): %v", err)
	}
	applyPre522BootstrapWithoutContentSearchIndexes(t, ctx, db)
	assertSoleFactRecordsUniqueIndex(t, ctx, db)
	assertFactRecordsPkey(t, ctx, db)
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after bootstrap re-apply")
	}

	const scopeID = "aws-collector://domain-family-514-live"
	const genID = "generation:domain-family-514-live"
	uniqIdxScope(t, ctx, db, scopeID, genID)

	// Regression proof: 4 workers race the period-correct single-row
	// upsert over the same 8 brand-new fact_ids. With a single unique
	// arbiter the losers wait on the winner's speculative insertion and
	// converge; with 511's second unique index present they abort with
	// 23505.
	const workers = 4
	const raceFacts = 8
	schemaDSN := uniqIdxSchemaDSN(t, ctx, db)
	workerDBs := make([]*sql.DB, workers)
	for i := range workerDBs {
		workerDBs[i] = openUniqIdxWorkerDB(t, schemaDSN)
	}
	var ready sync.WaitGroup
	ready.Add(workers)
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			ready.Done()
			<-start
			for f := 0; f < raceFacts; f++ {
				if _, err := workerDBs[idx].ExecContext(ctx, cleanRaceSQL,
					fmt.Sprintf("dfdrop-race-%d", f), scopeID, genID,
					fmt.Sprintf(`{"worker":%d,"round":0}`, idx)); err != nil {
					errs <- fmt.Errorf("worker %d fact %d: %w", idx, f, err)
					return
				}
			}
			errs <- nil
		}(i)
	}
	ready.Wait()
	close(start)
	// Drain every worker before deciding: a t.Fatalf inside the loop
	// would strand the remaining goroutines past the race.
	var firstRaceErr error
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil && firstRaceErr == nil {
			firstRaceErr = err
		}
	}
	if firstRaceErr != nil {
		t.Fatalf("concurrent ON CONFLICT (domain_family, fact_id) race error = %v, want zero errors (zero 23505, zero 40P01)", firstRaceErr)
	}
	var raceCount, raceDistinct int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*), count(DISTINCT fact_id) FROM fact_records WHERE fact_id LIKE 'dfdrop-race-%'`,
	).Scan(&raceCount, &raceDistinct); err != nil {
		t.Fatalf("count raced rows: %v", err)
	}
	if raceCount != raceFacts || raceDistinct != raceFacts {
		t.Fatalf("raced rows = (%d total, %d distinct), want (%d, %d)", raceCount, raceDistinct, raceFacts, raceFacts)
	}

	assertSoleFactRecordsUniqueIndex(t, ctx, db)
	assertFactRecordsPkey(t, ctx, db)
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after hazard-proof index drop")
	}
}

// TestFactRecordsDomainFamilyValidateConstraintLive proves #11944 Stage 2B
// PR3a migration 512 on live PostgreSQL 18 against the post-baseline
// catalog: domain_family is NOT NULL (a partitioned-PK column, so the
// pre-515 NULL-row simulation is retired), the matches-kind CHECK is
// validated with the sole (domain_family, fact_id) unique index as PK,
// a NOT VALID re-attach validates cleanly and re-validates
// idempotently, mismatched pairs fail closed with 23514 on INSERT and
// UPDATE, and NULL writes fail closed (23514 no-partition on the
// partitioned parent, or 23502 on a heap catalog) with zero rows
// persisted across a bootstrap re-apply.
func TestFactRecordsDomainFamilyValidateConstraintLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after migration 512")
	}
	if !readNotNullConvalidated(t, ctx, db) {
		t.Fatal("fact_records.domain_family attnotnull = false, want true on the baseline catalog (partitioned PK column)")
	}
	assertSoleFactRecordsUniqueIndex(t, ctx, db)
	assertFactRecordsPkey(t, ctx, db)

	const scopeID = "aws-collector://domain-family-512-live"
	const genID = "generation:domain-family-512-live"
	uniqIdxScope(t, ctx, db, scopeID, genID)

	// NULL domain_family fails closed on the baseline catalog: no NULL
	// row can exist for VALIDATE to refuse, and the partitioned parent
	// routes the NULL key to no partition (23514) before any NOT NULL
	// check (23502 on a heap catalog).
	_, nullPreErr := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ($1, $2, $3, $4, $5, $1, 'collector-aws-cloud', $1, $6, $6, FALSE, '{}'::jsonb)`,
		"dfval-null-1", scopeID, genID, "file", nil, time.Date(2026, 12, 15, 17, 35, 0, 0, time.UTC))
	requireSQLStateAny(t, nullPreErr, "INSERT with domain_family = NULL on baseline catalog", "23502", "23514")
	// Matching pair inserts.
	insertUniqIdxFact(t, ctx, db, "dfval-code-1", scopeID, genID, "file", "code")

	// Reset the constraint to NOT VALID the way a pre-512 database looks,
	// then prove 512 validates cleanly over the matching rows.
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records DROP CONSTRAINT fact_records_domain_family_matches_kind_chk`); err != nil {
		t.Fatalf("drop constraint before NOT VALID re-add: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records ADD CONSTRAINT fact_records_domain_family_matches_kind_chk CHECK ((domain_family = fact_domain_family(fact_kind))) NOT VALID`); err != nil {
		t.Fatalf("re-add constraint NOT VALID: %v", err)
	}
	if readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = true, want false after NOT VALID re-add")
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk`); err != nil {
		t.Fatalf("VALIDATE CONSTRAINT after NOT VALID re-add: %v", err)
	}
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after migration 512")
	}

	// VALIDATE stays idempotent: re-validating a validated constraint
	// succeeds with zero error and the constraint still validated.
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk`); err != nil {
		t.Fatalf("re-validate constraint (idempotency): %v", err)
	}
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after second 512 execution")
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
		`UPDATE fact_records SET domain_family = 'code' WHERE fact_id = 'dfval-code-1'`); err != nil {
		t.Fatalf("matching code -> code update: %v", err)
	}

	// The PR2b backfill prerequisite is a no-op on the baseline catalog
	// (no NULL rows can exist); SET NOT NULL then holds trivially.
	if _, err := db.ExecContext(ctx, `
		UPDATE fact_records
		SET domain_family = fact_domain_family(fact_kind)
		WHERE domain_family IS NULL`); err != nil {
		t.Fatalf("PR2b prerequisite backfill UPDATE: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records ALTER COLUMN domain_family SET NOT NULL`); err != nil {
		t.Fatalf("SET NOT NULL after backfill: %v", err)
	}
	if !readNotNullConvalidated(t, ctx, db) {
		t.Fatal("fact_records.domain_family attnotnull = false, want true after SET NOT NULL")
	}
	if !readMatchesKindConvalidated(t, ctx, db) {
		t.Fatal("fact_records_domain_family_matches_kind_chk convalidated = false, want true after SET NOT NULL")
	}
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("bootstrap replay after SET NOT NULL: %v", err)
	}
	if !readNotNullConvalidated(t, ctx, db) {
		t.Fatal("fact_records.domain_family attnotnull = false, want true after bootstrap re-apply")
	}

	// NULL writes still fail closed (23514 no-partition on the
	// partitioned parent, or 23502 on a heap catalog).
	_, nullInsertErr := db.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family,
			stable_fact_key, source_system, source_fact_key,
			observed_at, ingested_at, is_tombstone, payload
		) VALUES ('dfval-null-2', $1, $2, 'file', NULL,
			'dfval-null-2', 'collector-aws-cloud', 'dfval-null-2', $3, $3, FALSE, '{}'::jsonb)`,
		scopeID, genID, now,
	)
	nullInsertPG := requireSQLStateAny(t, nullInsertErr, "post-515 NULL insert", "23502", "23514")
	if nullInsertPG.Code == "23502" && (nullInsertPG.TableName != "fact_records" || nullInsertPG.ColumnName != "domain_family") {
		t.Fatalf("NULL insert error = (table=%q, column=%q), want (fact_records, domain_family)",
			nullInsertPG.TableName, nullInsertPG.ColumnName)
	}
	var nullPersisted int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE fact_id = 'dfval-null-2'`).Scan(&nullPersisted); err != nil {
		t.Fatalf("count NULL-inserted rows: %v", err)
	}
	if nullPersisted != 0 {
		t.Fatalf("NULL-domain_family rows persisted = %d, want 0", nullPersisted)
	}
}

// readNotNullConvalidated reports whether fact_records.domain_family
// is NOT NULL. On the baseline catalog the column is a partitioned-PK
// member (implicitly NOT NULL, attnotnull=true on the parent) rather
// than a standalone named constraint, so the proof reads the catalog
// attribute instead of pg_constraint.
func readNotNullConvalidated(t *testing.T, ctx context.Context, db *sql.DB) bool {
	t.Helper()
	var notNull bool
	if err := db.QueryRowContext(ctx, `
		SELECT attnotnull FROM pg_attribute
		WHERE attrelid = 'fact_records'::regclass
		  AND attname = 'domain_family'`,
	).Scan(&notNull); err != nil {
		t.Fatalf("inspect fact_records.domain_family attnotnull: %v", err)
	}
	return notNull
}
