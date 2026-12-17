// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	domainFamilyLockClass int32 = 5318
	domainFamilyLockID    int32 = 11944
	domainFamilyScaleRows int64 = 10000
	domainFamilyProdRows        = 45712443.0
)

// applyPre515BootstrapWithoutContentSearchIndexes bootstraps the deferred
// content-search-index layout through migration 514 (pre-515 schema) on an
// isolated test schema, skipping public-only authority definitions exactly
// as ApplyBootstrapWithoutContentSearchIndexes does. It fails closed unless
// migration 515 is present-but-excluded and its constraint row is absent,
// so NULL-domain_family backfill proofs keep proving real pre-515 behavior.
func applyPre515BootstrapWithoutContentSearchIndexes(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	kept := make([]postgres.Definition, 0, 512)
	saw515 := false
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == "fact_records_domain_family_not_null_not_valid" {
			saw515 = true
			break
		}
		if def.PublicOnly {
			continue
		}
		kept = append(kept, def)
	}
	if !saw515 {
		t.Fatal("migration 515 fact_records_domain_family_not_null_not_valid missing from bootstrap definitions")
	}
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, kept); err != nil {
		t.Fatalf("apply bootstrap definitions through 514: %v", err)
	}
	var notNullExists bool
	if err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_constraint
			WHERE conrelid = 'fact_records'::regclass
			  AND conname = 'fact_records_domain_family_not_null'
		)`).Scan(&notNullExists); err != nil {
		t.Fatalf("probe 515 constraint absence: %v", err)
	}
	if notNullExists {
		t.Fatal("fact_records_domain_family_not_null exists after pre-515 bootstrap, want absent")
	}
}

// applyPre522BootstrapWithoutContentSearchIndexes replays the bootstrap
// prefix before the 522 cutover for PR1/PR2a contracts that predate the
// cutover (23502 on NULL family, CHECK failure on cross-family conflict,
// fact_id-keyed pkey): fact_records stays a heap. Public-only definitions
// are skipped on isolated test schemas exactly as the production bootstrap
// does.
func applyPre522BootstrapWithoutContentSearchIndexes(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	kept := make([]postgres.Definition, 0, 512)
	sawCutover := false
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == "fact_records_partition_cutover" {
			sawCutover = true
			break
		}
		if def.PublicOnly {
			continue
		}
		kept = append(kept, def)
	}
	if !sawCutover {
		t.Fatal("migration 522 fact_records_partition_cutover missing from bootstrap definitions")
	}
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, kept); err != nil {
		t.Fatalf("apply pre-522 bootstrap prefix: %v", err)
	}
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("probe live fact_records relkind: %v", err)
	}
	if relkind != "r" {
		t.Fatalf("live fact_records relkind = %q after pre-522 bootstrap, want heap 'r'", relkind)
	}
}

func openFactDomainFamilyBackfillLiveDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR2b live PG18 backfill proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "domain_family_507", func(ctx context.Context, database *sql.DB) error {
		applyPre515BootstrapWithoutContentSearchIndexes(t, ctx, database)
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)

	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read isolated schema: %v", err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()
	return ctx, db, parsed.String()
}

func seedDomainFamilyBackfillScopeGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)
		ON CONFLICT (scope_id) DO NOTHING`, scopeID, now); err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, now); err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

func insertDomainFamilyFactRow(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, factID, kind string, domainFamily any, payload string) {
	t.Helper()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if payload == "" {
		payload = "{}"
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1, $2, $3, $4, $5, $1, 'git', $1, $6, $6, FALSE, $7::jsonb)`,
		factID, scopeID, genID, kind, domainFamily, now, payload); err != nil {
		t.Fatalf("insert fact_record %s (%s): %v", factID, kind, err)
	}
}

func resetDomainFamilyBackfillState(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`DELETE FROM fact_records_domain_family_backfill_markers`,
		`DELETE FROM fact_records_domain_family_backfill_progress`,
		`DELETE FROM fact_records`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("reset %q: %v", stmt, err)
		}
	}
}

func readDomainFamilyProgress(t *testing.T, ctx context.Context, db *sql.DB) (string, int64, int) {
	t.Helper()
	var cursor string
	var rowsUpdated int64
	var sweep int
	err := db.QueryRowContext(ctx, `
		SELECT cursor_fact_id, sweep_rows_updated, sweep_number
		FROM fact_records_domain_family_backfill_progress
		WHERE marker_name = $1`, postgres.FactRecordsDomainFamilyBackfillMarker,
	).Scan(&cursor, &rowsUpdated, &sweep)
	if err != nil {
		t.Fatalf("read progress row: %v", err)
	}
	return cursor, rowsUpdated, sweep
}

// TestFactRecordsDomainFamilyBackfillLive proves #11944 Stage 2B PR2b on live
// PostgreSQL 18: zero domain_family index (514 dropped 511's composite
// unique index), fail-closed batch rollback without cursor
// advance, resumable DB-cursor crash recovery, MaxOpenConns=1 safety, two-sweep
// behind-cursor convergence, advisory lock (5318, 11944), concurrent passes,
// 10k-row pkey EXPLAIN (no seq scan / no sort), WAL bytes, and VALIDATE CONSTRAINT.
func TestFactRecordsDomainFamilyBackfillLive(t *testing.T) {
	ctx, db, schemaDSN := openFactDomainFamilyBackfillLiveDB(t)
	const scopeID = "git-repository-scope:domain-family-507-live"
	const genID = "generation:domain-family-507-live"
	seedDomainFamilyBackfillScopeGen(t, ctx, db, scopeID, genID)

	t.Run("no_partial_index_fail_closed_and_fastpath", func(t *testing.T) {
		var badIndexCount int
		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM pg_index ix
			JOIN pg_class tbl ON tbl.oid = ix.indrelid
			JOIN pg_namespace ns ON ns.oid = tbl.relnamespace
			JOIN pg_class idx ON idx.oid = ix.indexrelid
			LEFT JOIN pg_attribute attr ON attr.attrelid = tbl.oid AND attr.attnum = ANY(ix.indkey) AND attr.attname = 'domain_family'
			WHERE ns.nspname = current_schema()
			  AND tbl.relname = 'fact_records'
			  AND (
			    idx.relname ILIKE '%domain_family%'
			    OR attr.attnum IS NOT NULL
			    OR COALESCE(pg_get_expr(ix.indpred, ix.indrelid), '') ILIKE '%domain_family%'
			    OR COALESCE(pg_get_expr(ix.indexprs, ix.indrelid), '') ILIKE '%domain_family%'
			  )`,
		).Scan(&badIndexCount); err != nil || badIndexCount != 0 {
			t.Fatalf("domain_family indexes on fact_records = (%d, %v), want (0, nil)", badIndexCount, err)
		}

		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-01-pre-code", "file", "code", "")
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-02-pre-cloud", "collector-aws-cloud.snapshot", "cloud_infra", "")
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-03-file", "file", nil, "")
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-04-aws", "collector-aws-cloud.record", nil, "")
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-04z-bad", "unmapped_future_kind", nil, `{"canary_secret":"never-leak-payload"}`)
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-05-reducer", "reducer_workload_identity", nil, "")
		insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, "bf-06-shared", "shared_followup", nil, "")

		store := postgres.SQLDB{DB: db}
		_, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 3})
		if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
			t.Fatalf("unmapped kind err = %v, want wrapping ErrUnknownFactDomainFamily", err)
		}
		if !strings.Contains(err.Error(), "bf-04z-bad") || !strings.Contains(err.Error(), "unmapped_future_kind") {
			t.Fatalf("error %q must identify fact_id and fact_kind", err.Error())
		}
		if strings.Contains(err.Error(), "canary_secret") || strings.Contains(err.Error(), "never-leak-payload") {
			t.Fatalf("error %q leaked fact payload", err.Error())
		}

		var bf03Family sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT domain_family FROM fact_records WHERE fact_id = 'bf-03-file'`).Scan(&bf03Family); err != nil || bf03Family.Valid {
			t.Fatalf("bf-03-file after rolled-back batch = (%q valid=%v, err=%v), want NULL", bf03Family.String, bf03Family.Valid, err)
		}
		if ready, rErr := postgres.FactRecordsDomainFamilyReady(ctx, store); rErr != nil || ready {
			t.Fatalf("ready after failed batch = (%v, %v), want (false, nil)", ready, rErr)
		}

		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE fact_id = 'bf-04z-bad'`); err != nil {
			t.Fatalf("delete bad row: %v", err)
		}
		rep1, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 3})
		if err != nil || !rep1.SweepComplete || rep1.Ready || rep1.MarkedReady || rep1.RowsUpdated != 4 {
			t.Fatalf("sweep 1 = (%+v, %v), want SweepComplete=true Ready=false RowsUpdated=4", rep1, err)
		}
		rep2, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 3})
		if err != nil || !rep2.Ready || !rep2.MarkedReady || rep2.RowsUpdated != 0 {
			t.Fatalf("sweep 2 = (%+v, %v), want Ready=true MarkedReady=true RowsUpdated=0", rep2, err)
		}
		repFast, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{})
		if err != nil || !repFast.AlreadyReady || !repFast.Ready || repFast.BatchesRun != 0 {
			t.Fatalf("fast path = (%+v, %v), want AlreadyReady=true Ready=true BatchesRun=0", repFast, err)
		}

		var mismatched int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE domain_family IS DISTINCT FROM fact_domain_family(fact_kind)`).Scan(&mismatched); err != nil || mismatched != 0 {
			t.Fatalf("mismatched/null rows = (%d, %v), want (0, nil)", mismatched, err)
		}
	})

	t.Run("cursor_resume_single_conn_and_two_sweep_behind_cursor", func(t *testing.T) {
		resetDomainFamilyBackfillState(t, ctx, db)
		for i := 1; i <= 6; i++ {
			insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, fmt.Sprintf("r-%02d", i), "file", nil, "")
		}

		oneConnDB, err := sql.Open("pgx", schemaDSN)
		if err != nil {
			t.Fatalf("open single-conn db: %v", err)
		}
		oneConnDB.SetMaxOpenConns(1)
		defer func() { _ = oneConnDB.Close() }()

		singleCtx, singleCancel := context.WithTimeout(ctx, 5*time.Second)
		defer singleCancel()
		repOne, err := postgres.RunFactRecordsDomainFamilyBackfillPass(singleCtx, postgres.SQLDB{DB: oneConnDB}, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 1, PageSize: 2})
		if err != nil || repOne.RowsUpdated != 2 || !strings.HasPrefix(repOne.CursorFactID, "ctid:") || repOne.SweepComplete || repOne.Ready {
			t.Fatalf("MaxOpenConns=1 pass = (%+v, %v), want RowsUpdated=2 ctid cursor", repOne, err)
		}
		_ = oneConnDB.Close()

		// Brand-new pool (simulates process kill/restart with zero in-memory state).
		pool2, err := sql.Open("pgx", schemaDSN)
		if err != nil {
			t.Fatalf("open restart pool2: %v", err)
		}
		defer func() { _ = pool2.Close() }()
		repRestart, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, postgres.SQLDB{DB: pool2}, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 1, PageSize: 2})
		if err != nil || repRestart.RowsUpdated != 2 || !strings.HasPrefix(repRestart.CursorFactID, "ctid:") || repRestart.CursorFactID == repOne.CursorFactID {
			t.Fatalf("restart pool2 = (%+v, %v), want RowsUpdated=2 advanced ctid cursor", repRestart, err)
		}
		if cursor, sweepRows, sweepNum := readDomainFamilyProgress(t, ctx, pool2); cursor != repRestart.CursorFactID || sweepRows != 4 || sweepNum != 1 {
			t.Fatalf("persisted progress = (%q, %d, %d), want (%q, 4, 1)", cursor, sweepRows, sweepNum, repRestart.CursorFactID)
		}
		_ = pool2.Close()

		pool3, err := sql.Open("pgx", schemaDSN)
		if err != nil {
			t.Fatalf("open pool3: %v", err)
		}
		defer func() { _ = pool3.Close() }()
		store3 := postgres.SQLDB{DB: pool3}
		repEndSweep1, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store3, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 2})
		if err != nil || !repEndSweep1.SweepComplete || repEndSweep1.Ready || repEndSweep1.MarkedReady || repEndSweep1.SweepNumber != 2 {
			t.Fatalf("end sweep 1 = (%+v, %v), want SweepComplete=true Ready=false SweepNumber=2", repEndSweep1, err)
		}
		if cursor2, rows2, sweep2 := readDomainFamilyProgress(t, ctx, pool3); cursor2 != "ctid:(0,0)" || rows2 != 0 || sweep2 != 2 {
			t.Fatalf("post-sweep1 progress = (%q, %d, %d), want ('ctid:(0,0)', 0, 2)", cursor2, rows2, sweep2)
		}

		// Late row strictly behind old cursor forces Sweep 2 retry -> Sweep 3 readiness.
		insertDomainFamilyFactRow(t, ctx, pool3, scopeID, genID, "a-behind-cursor", "collector-aws-cloud.warning", nil, "")
		repSweep2, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store3, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 2})
		if err != nil || !repSweep2.SweepComplete || repSweep2.Ready || repSweep2.MarkedReady || repSweep2.RowsUpdated != 1 || repSweep2.SweepNumber != 3 {
			t.Fatalf("sweep 2 = (%+v, %v), want SweepComplete=true Ready=false RowsUpdated=1 SweepNumber=3", repSweep2, err)
		}
		repSweep3, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store3, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 2})
		if err != nil || !repSweep3.SweepComplete || !repSweep3.Ready || !repSweep3.MarkedReady || repSweep3.RowsUpdated != 0 {
			t.Fatalf("sweep 3 = (%+v, %v), want Ready=true MarkedReady=true RowsUpdated=0", repSweep3, err)
		}
	})

	t.Run("advisory_lock_5318_11944_and_concurrent_passes", func(t *testing.T) {
		conn1, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open conn1: %v", err)
		}
		defer func() {
			_, _ = conn1.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1, $2)`, domainFamilyLockClass, domainFamilyLockID)
			_ = conn1.Close()
		}()
		conn2, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open conn2: %v", err)
		}
		defer func() {
			_, _ = conn2.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1, $2)`, domainFamilyLockClass, domainFamilyLockID)
			_ = conn2.Close()
		}()

		var locked bool
		if err := conn1.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil || !locked {
			t.Fatalf("conn1 lock = (%v, %v), want (true, nil)", locked, err)
		}
		if err := conn2.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil || locked {
			t.Fatalf("conn2 contended lock = (%v, %v), want (false, nil)", locked, err)
		}
		if err := conn1.QueryRowContext(ctx, `SELECT pg_advisory_unlock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil || !locked {
			t.Fatalf("conn1 unlock = (%v, %v), want (true, nil)", locked, err)
		}
		if err := conn2.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil || !locked {
			t.Fatalf("conn2 takeover lock = (%v, %v), want (true, nil)", locked, err)
		}
		_ = conn2.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn2.Close()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if err := conn1.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil {
				t.Fatalf("conn1 crashed-holder takeover err = %v", err)
			}
			if locked || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !locked {
			t.Fatalf("conn1 crashed-holder takeover = (false, nil), want (true, nil)")
		}
		if err := conn1.QueryRowContext(ctx, `SELECT pg_advisory_unlock($1, $2)`, domainFamilyLockClass, domainFamilyLockID).Scan(&locked); err != nil || !locked {
			t.Fatalf("conn1 final unlock = (%v, %v), want (true, nil)", locked, err)
		}

		resetDomainFamilyBackfillState(t, ctx, db)
		for i := 1; i <= 20; i++ {
			insertDomainFamilyFactRow(t, ctx, db, scopeID, genID, fmt.Sprintf("conc-%02d", i), "shared_followup", nil, "")
		}
		store := postgres.SQLDB{DB: db}
		var wg sync.WaitGroup
		errCh := make(chan error, 3)
		for range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for step := 0; step < 50; step++ {
					rep, passErr := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 2, PageSize: 3})
					if passErr != nil {
						errCh <- passErr
						return
					}
					if rep.Ready {
						return
					}
				}
				errCh <- errors.New("concurrent worker exceeded max steps without convergence")
			}()
		}
		wg.Wait()
		close(errCh)
		for passErr := range errCh {
			t.Fatalf("concurrent pass error: %v", passErr)
		}
		var remainingNulls int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE domain_family IS NULL`).Scan(&remainingNulls); err != nil || remainingNulls != 0 {
			t.Fatalf("remaining NULLs after concurrent passes = (%d, %v), want (0, nil)", remainingNulls, err)
		}
	})

	t.Run("scale_10k_explain_wal_and_validate_constraint", func(t *testing.T) {
		resetDomainFamilyBackfillState(t, ctx, db)
		now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT
				'scale-' || to_char(g.i, 'FM000000'), $1, $2,
				CASE (g.i % 4)
					WHEN 0 THEN 'file'
					WHEN 1 THEN 'collector-aws-cloud.record'
					WHEN 2 THEN 'reducer_workload_identity'
					ELSE 'shared_followup'
				END,
				NULL, 'scale-' || to_char(g.i, 'FM000000'), 'git', 'scale-' || to_char(g.i, 'FM000000'), $3, $3, FALSE, '{}'::jsonb
			FROM generate_series(1, $4) AS g(i)`,
			scopeID, genID, now, domainFamilyScaleRows); err != nil {
			t.Fatalf("seed %d scale rows: %v", domainFamilyScaleRows, err)
		}
		if _, err := db.ExecContext(ctx, `VACUUM ANALYZE fact_records`); err != nil {
			t.Fatalf("VACUUM ANALYZE fact_records: %v", err)
		}

		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open explain conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, `
			PREPARE domain_family_batch_plan (tid, tid, int) AS
			SELECT ctid::text AS row_ctid, fact_id, fact_kind FROM fact_records
			WHERE ctid > $1 AND ctid < $2 AND domain_family IS NULL ORDER BY ctid ASC LIMIT $3`,
		); err != nil {
			t.Fatalf("prepare explain plan: %v", err)
		}
		rows, err := conn.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) EXECUTE domain_family_batch_plan('(0,0)', '(16,1)', 1000)`)
		if err != nil {
			t.Fatalf("run EXPLAIN (ANALYZE, BUFFERS): %v", err)
		}
		var planLines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				t.Fatalf("scan EXPLAIN line: %v", err)
			}
			planLines = append(planLines, line)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatalf("iterate EXPLAIN lines: %v", err)
		}
		_ = rows.Close()
		planText := strings.Join(planLines, "\n")
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) on %d-row fact_records ctid batch:\n%s", domainFamilyScaleRows, planText)
		if !strings.Contains(planText, "Tid Range Scan on fact_records") {
			t.Fatalf("EXPLAIN did not use Tid Range Scan on fact_records:\n%s", planText)
		}
		if strings.Contains(planText, "Seq Scan on fact_records") {
			t.Fatalf("EXPLAIN used forbidden Seq Scan on fact_records:\n%s", planText)
		}

		var walBefore string
		if err := db.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&walBefore); err != nil {
			t.Fatalf("read walBefore: %v", err)
		}
		start := time.Now()
		store := postgres.SQLDB{DB: db}
		rep10k, err := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{
			BatchesPerPass: 10, PageSize: 1000, PassBudget: time.Minute,
		})
		if err != nil || rep10k.RowsUpdated != domainFamilyScaleRows {
			t.Fatalf("backfill 10k pass = (%+v, %v), want RowsUpdated=%d", rep10k, err, domainFamilyScaleRows)
		}
		elapsed10k := time.Since(start)
		var walAfter string
		var walBytes int64
		if err := db.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&walAfter); err != nil {
			t.Fatalf("read walAfter: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff($1::pg_lsn, $2::pg_lsn)::bigint`, walAfter, walBefore).Scan(&walBytes); err != nil {
			t.Fatalf("pg_wal_lsn_diff: %v", err)
		}
		if walBytes <= 0 {
			t.Fatalf("walBytes = %d, want > 0", walBytes)
		}

		for step := 0; step < 5; step++ {
			rep, drainErr := postgres.RunFactRecordsDomainFamilyBackfillPass(ctx, store, postgres.FactRecordsDomainFamilyBackfillOptions{BatchesPerPass: 5, PageSize: 1000})
			if drainErr != nil {
				t.Fatalf("drain 10k step %d: %v", step, drainErr)
			}
			if rep.Ready {
				break
			}
		}
		if ready, err := postgres.FactRecordsDomainFamilyReady(ctx, store); err != nil || !ready {
			t.Fatalf("ready after 10k drain = (%v, %v), want (true, nil)", ready, err)
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records VALIDATE CONSTRAINT fact_records_domain_family_matches_kind_chk`); err != nil {
			t.Fatalf("VALIDATE CONSTRAINT failed: %v", err)
		}
		var convalidated bool
		if err := db.QueryRowContext(ctx, `
			SELECT convalidated FROM pg_constraint
			WHERE conrelid = 'fact_records'::regclass AND conname = 'fact_records_domain_family_matches_kind_chk'`,
		).Scan(&convalidated); err != nil || !convalidated {
			t.Fatalf("post-validate convalidated = (%v, %v), want (true, nil)", convalidated, err)
		}

		bytesPerRow := float64(walBytes) / float64(domainFamilyScaleRows)
		extrapBytes := bytesPerRow * domainFamilyProdRows
		t.Logf("10,000-row fixture WAL sample (preliminary linear extrapolation only, not a production-cardinality measurement): elapsed=%s wal_lsn=%s..%s total_wal_bytes=%d bytes_per_row=%.2f linear_extrapolation_45712443_rows=%.2f GiB (%.2f GB)",
			elapsed10k, walBefore, walAfter, walBytes, bytesPerRow, extrapBytes/(1024*1024*1024), extrapBytes/1e9)
	})
}
