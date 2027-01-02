// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
)

// allDomainFamilyKinds returns every kind in the closed Go contract, sorted.
// It reads facts.AllFactKindDomainFamilies dynamically (a copy isolated from
// the package map) instead of maintaining a hand-written list, so any future
// kind registration is automatically covered by the parity proof below — and
// any kind missing from migration 509's SQL CASE fails the closed-set check.
func allDomainFamilyKinds(t *testing.T) []string {
	t.Helper()
	all := facts.AllFactKindDomainFamilies()
	if len(all) == 0 {
		t.Fatal("facts.AllFactKindDomainFamilies() returned zero entries")
	}
	kinds := make([]string, 0, len(all))
	for kind := range all {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	return kinds
}

func openFactDomainFamilyLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR1 live PG18 parity proof")
	}
	// Wave 2A: the proof schema is the shipped partitioned baseline;
	// the 23502/23514 fail-closed contracts hold on the partitioned
	// catalog (parent NOT NULL + leaf CHECK constraints).
	db := postgresproof.OpenIsolatedSchema(t, dsn, "domain_family_506", func(ctx context.Context, database *sql.DB) error {
		applyPre522BootstrapWithoutContentSearchIndexes(t, ctx, database)
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

// applyPre522BootstrapWithoutContentSearchIndexes re-applies the deferred
// v1 baseline definitions (without content trigram indexes). Wave 2A
// retired the pre-524 heap prefix: fact_records ships partitioned in the
// baseline, so callers that used this helper to re-assert bootstrap-prefix
// catalog contracts now re-apply the deferred baseline (idempotent) and
// pin the final partitioned shape. Public-only definitions are skipped on
// isolated test schemas exactly as the production bootstrap does.
func applyPre522BootstrapWithoutContentSearchIndexes(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	kept := make([]postgres.Definition, 0, 512)
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.PublicOnly {
			continue
		}
		kept = append(kept, def)
	}
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, kept); err != nil {
		t.Fatalf("apply deferred baseline definitions: %v", err)
	}
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("probe live fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("live fact_records relkind = %q after deferred baseline, want partitioned 'p'", relkind)
	}
}

// requireSQLStateAny is requireSQLState accepting any of wantCodes. PG18
// routes a NULL partition-key insert on partitioned fact_records before
// the parent NOT NULL check, so the same fail-closed write surfaces as
// 23514 (no partition) on the baseline catalog and 23502 (not-null
// violation) on a heap catalog; proofs accept either fail-closed code.
func requireSQLStateAny(t *testing.T, err error, label string, wantCodes ...string) *pgconn.PgError {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want SQLSTATE %v", label, wantCodes)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: error %T (%v) is not *pgconn.PgError (want SQLSTATE %v)", label, err, err, wantCodes)
	}
	for _, wantCode := range wantCodes {
		if pgErr.Code == wantCode {
			return pgErr
		}
	}
	t.Fatalf("%s: SQLSTATE = %s (%s), want %v", label, pgErr.Code, pgErr.Message, wantCodes)
	return pgErr
}

func requireSQLState(t *testing.T, err error, wantCode, label string) *pgconn.PgError {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: got nil error, want SQLSTATE %s", label, wantCode)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: error %T (%v) is not *pgconn.PgError (want SQLSTATE %s)", label, err, err, wantCode)
	}
	if pgErr.Code != wantCode {
		t.Fatalf("%s: SQLSTATE = %s (%s), want %s", label, pgErr.Code, pgErr.Message, wantCode)
	}
	return pgErr
}

// extractSQLMappedKinds parses every single-quoted fact_kind literal from the
// CASE trimmed WHEN ... branches of the latest fact_domain_family migration so
// the live test proves SQL maps the exact closed set of kinds that Go maps (no
// silent extras or gaps).
func extractSQLMappedKinds(t *testing.T, migrationSQL string) []string {
	t.Helper()
	start := strings.Index(migrationSQL, "CASE trimmed")
	end := strings.Index(migrationSQL, "END CASE;")
	if start < 0 || end <= start {
		t.Fatal("fact_domain_family migration missing CASE trimmed ... END CASE block")
	}
	caseBody := migrationSQL[start:end]
	whenBlockRE := regexp.MustCompile(`(?s)WHEN\s+(.*?)\s+THEN`)
	literalRE := regexp.MustCompile(`'([^']+)'`)
	matches := whenBlockRE.FindAllStringSubmatch(caseBody, -1)
	if len(matches) != 8 {
		t.Fatalf("fact_domain_family migration CASE WHEN branch count = %d, want 8 fixed families", len(matches))
	}
	var kinds []string
	for _, block := range matches {
		for _, lit := range literalRE.FindAllStringSubmatch(block[1], -1) {
			kinds = append(kinds, lit[1])
		}
	}
	slices.Sort(kinds)
	return kinds
}

// TestFactDomainFamilySQLParityAndConstraintLive proves #11944 Stage 2B PR1
// (and additive updates such as #12858 migration 509 and #13065 migration 542)
// on live PostgreSQL 18:
//  1. 100% Go<->SQL parity across every kind in the closed Go contract, read
//     dynamically via facts.AllFactKindDomainFamilies (including ASCII-only
//     whitespace trimming and exact closed-set equality against the latest
//     fact_domain_family migration 542's CASE branches), plus pg_proc metadata
//     (IMMUTABLE, PARALLEL SAFE, non-STRICT).
//  2. Fail-closed parity on NULL, blank, whitespace (ASCII-only trims map;
//     U+0085/U+00A0/U+2003-wrapped kinds fail), and unknown kinds in both Go
//     (ErrUnknownFactDomainFamily) and SQL (SQLSTATE 22023).
//  3. Metadata-only CHECK constraint fact_records_domain_family_matches_kind_chk
//     (validated by migration 512) accepts matching domain_family, rejects
//     mismatched domain_family with SQLSTATE 23514, and rejects unknown
//     fact_kind with non-null domain_family with SQLSTATE 22023 on both
//     INSERT and UPDATE; the 515/516 NOT NULL constraint rejects NULL
//     domain_family with SQLSTATE 23502 (old-binary NULL writes no
//     longer insert).
//  4. Re-applying migrations 506, 509, and 542 in order is idempotent with
//     zero error.
func TestFactDomainFamilySQLParityAndConstraintLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

	// Locate the latest fact_domain_family(TEXT) migration SQL in bootstrap
	// order (001_baseline.sql or any newer CREATE OR REPLACE FUNCTION migration).
	var latestFactDomainFamilySQL string
	for _, def := range postgres.BootstrapDefinitions() {
		if strings.Contains(def.SQL, "CREATE OR REPLACE FUNCTION fact_domain_family") {
			latestFactDomainFamilySQL = def.SQL
		}
	}
	if latestFactDomainFamilySQL == "" {
		t.Fatal("no bootstrap definition contains CREATE OR REPLACE FUNCTION fact_domain_family")
	}

	// 1. Verify pg_proc attributes for fact_domain_family(text).
	var provolatile, proparallel string
	var proisstrict bool
	if err := db.QueryRowContext(ctx, `
		SELECT provolatile::text, proparallel::text, proisstrict
		FROM pg_proc
		WHERE oid = 'fact_domain_family(text)'::regprocedure`,
	).Scan(&provolatile, &proparallel, &proisstrict); err != nil {
		t.Fatalf("inspect pg_proc for fact_domain_family(text): %v", err)
	}
	if provolatile != "i" || proparallel != "s" || proisstrict {
		t.Fatalf("fact_domain_family(text) pg_proc = (volatile=%q, parallel=%q, strict=%v), want ('i', 's', false)",
			provolatile, proparallel, proisstrict)
	}

	// 2. Build the full kind union dynamically from the closed Go map and verify
	// exact closed-set equality with migration 509's SQL CASE branches. The
	// registry and extracted-family enumerations stay as independent
	// cross-checks that the dynamic map did not silently shrink.
	allKinds := allDomainFamilyKinds(t)
	goFamilies := facts.AllFactKindDomainFamilies()
	for _, entry := range facts.FactKindRegistry() {
		if _, ok := goFamilies[entry.Kind]; !ok {
			t.Fatalf("registered kind %q missing from facts.AllFactKindDomainFamilies()", entry.Kind)
		}
	}

	sqlKinds := extractSQLMappedKinds(t, latestFactDomainFamilySQL)
	if !slices.Equal(allKinds, sqlKinds) {
		t.Fatalf("SQL mapped kind set (%d) differs from Go expected kind set (%d)", len(sqlKinds), len(allKinds))
	}

	// 3. Assert 100% Go<->SQL parity for every mapped kind plus whitespace trimming.
	for _, kind := range allKinds {
		wantFamily, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("Go DomainFamilyForFactKind(%q) error = %v, want nil", kind, err)
		}
		var gotFamily string
		if err := db.QueryRowContext(ctx, `SELECT fact_domain_family($1)`, kind).Scan(&gotFamily); err != nil {
			t.Fatalf("SQL fact_domain_family(%q) error = %v, want %q", kind, err, wantFamily)
		}
		if gotFamily != wantFamily {
			t.Fatalf("Go<->SQL mismatch for %q: SQL=%q Go=%q", kind, gotFamily, wantFamily)
		}
	}
	for _, raw := range []string{"  collector-aws-cloud.record  ", "\tshared_followup\n", " \rfile\t ", "\vparsed_file_data\f", "documentation_document"} {
		wantFamily, err := facts.DomainFamilyForFactKind(raw)
		if err != nil {
			t.Fatalf("Go DomainFamilyForFactKind(%q) error = %v, want nil", raw, err)
		}
		var gotFamily string
		if err := db.QueryRowContext(ctx, `SELECT fact_domain_family($1)`, raw).Scan(&gotFamily); err != nil {
			t.Fatalf("SQL fact_domain_family(%q) error = %v, want %q", raw, err, wantFamily)
		}
		if gotFamily != wantFamily {
			t.Fatalf("trimmed Go<->SQL mismatch for %q: SQL=%q Go=%q", raw, gotFamily, wantFamily)
		}
	}

	// 4. Assert fail-closed parity on NULL, blank, whitespace, and unknown kinds.
	var nullOut string
	nullErr := db.QueryRowContext(ctx, `SELECT fact_domain_family(NULL::text)`).Scan(&nullOut)
	nullPG := requireSQLState(t, nullErr, "22023", "fact_domain_family(NULL)")
	if !strings.Contains(nullPG.Message, "unknown fact domain family: <null>") {
		t.Fatalf("fact_domain_family(NULL) message = %q, want substring %q",
			nullPG.Message, "unknown fact domain family: <null>")
	}

	// Wider Unicode spaces (U+0085 NEL, U+00A0 NBSP, U+2003 EM SPACE) are outside
	// both the Go cutset and SQL's btrim set, so kinds wrapped in them fail
	// closed on both sides instead of mapping.
	invalidKinds := []string{
		"",
		"   ",
		"\t\n\r",
		"\u0085file\u0085",
		"\u00a0file\u00a0",
		"\u2003file\u2003",
		"\u00a0file",
		"file\u00a0",
		"unknown_fact_kind",
		"unmapped.synthetic_kind",
		"collector-aws-cloud.unknown",
		"aws_unknown_unregistered",
		"crossplane_",
	}
	for _, bad := range invalidKinds {
		if got, err := facts.DomainFamilyForFactKind(bad); !errors.Is(err, facts.ErrUnknownFactDomainFamily) || got != "" {
			t.Fatalf("Go DomainFamilyForFactKind(%q) = (%q, %v), want ('', ErrUnknownFactDomainFamily)", bad, got, err)
		}
		var sqlOut string
		sqlErr := db.QueryRowContext(ctx, `SELECT fact_domain_family($1)`, bad).Scan(&sqlOut)
		requireSQLState(t, sqlErr, "22023", "fact_domain_family("+bad+")")
	}

	// 5. Verify CHECK constraint catalog state (validated by 512) and runtime enforcement.
	var contype string
	var convalidated bool
	if err := db.QueryRowContext(ctx, `
		SELECT contype::text, convalidated
		FROM pg_constraint
		WHERE conrelid = 'fact_records'::regclass
		  AND conname = 'fact_records_domain_family_matches_kind_chk'`,
	).Scan(&contype, &convalidated); err != nil {
		t.Fatalf("inspect pg_constraint for fact_records_domain_family_matches_kind_chk: %v", err)
	}
	if contype != "c" || !convalidated {
		t.Fatalf("constraint state = (contype=%q, convalidated=%v), want ('c', true)", contype, convalidated)
	}

	now := time.Date(2026, 12, 15, 17, 35, 0, 0, time.UTC)
	const scopeID = "aws-collector://domain-family-506-live"
	const genID = "generation:domain-family-506-live"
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

	insertFact := func(factID, kind string, domainFamily any) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (
				fact_id, scope_id, generation_id, fact_kind, domain_family,
				stable_fact_key, source_system, source_fact_key,
				observed_at, ingested_at, is_tombstone, payload
			) VALUES ($1, $2, $3, $4, $5, $1, 'collector-aws-cloud', $1, $6, $6, FALSE, '{}'::jsonb)`,
			factID, scopeID, genID, kind, domainFamily, now,
		)
		return err
	}

	// (a) NULL domain_family fails closed: PG18 routes the partitioned
	// parent before the NOT NULL check, so the baseline catalog surfaces
	// 23514 (no partition for the NULL key) where a heap catalog surfaces
	// 23502 on the 515/516 NOT NULL constraint. Either fail-closed code
	// persists zero rows; the column itself is NOT NULL (partitioned PK).
	nullInsertErr := insertFact("fact-null-compat", "collector-aws-cloud.record", nil)
	nullInsertPG := requireSQLStateAny(t, nullInsertErr, "INSERT with domain_family = NULL", "23502", "23514")
	if nullInsertPG.Code == "23502" && (nullInsertPG.TableName != "fact_records" || nullInsertPG.ColumnName != "domain_family") {
		t.Fatalf("NULL insert error = (table=%q, column=%q), want (fact_records, domain_family)",
			nullInsertPG.TableName, nullInsertPG.ColumnName)
	}
	if !readNotNullConvalidated(t, ctx, db) {
		t.Fatal("fact_records.domain_family attnotnull = false, want true on the baseline catalog")
	}
	var nullRowCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE fact_id = 'fact-null-compat'`).Scan(&nullRowCount); err != nil || nullRowCount != 0 {
		t.Fatalf("fact-null-compat rows = (%d, %v), want (0, nil)", nullRowCount, err)
	}

	// (b) Matching domain_family succeeds for all 3 collector-aws-cloud.* kinds,
	// aws_cloudtrail_activity_summary, and shared_followup.
	for _, tc := range []struct {
		id     string
		kind   string
		family string
	}{
		{"fact-aws-record", "collector-aws-cloud.record", "cloud_infra"},
		{"fact-aws-snapshot", "collector-aws-cloud.snapshot", "cloud_infra"},
		{"fact-aws-warning", "collector-aws-cloud.warning", "cloud_infra"},
		{"fact-aws-cloudtrail-summary", "aws_cloudtrail_activity_summary", "cloud_infra"},
		{"fact-scanning-coverage", "security_alert.scanning_coverage", "supply_chain"},
		{"fact-shared-followup", "shared_followup", "code"},
	} {
		if err := insertFact(tc.id, tc.kind, tc.family); err != nil {
			t.Fatalf("INSERT matching (%s, %s) failed: %v", tc.kind, tc.family, err)
		}
	}

	// (c) Mismatched domain_family fails with SQLSTATE 23514 (check_violation).
	mismatchErr := insertFact("fact-mismatch", "collector-aws-cloud.record", "code")
	mismatchPG := requireSQLState(t, mismatchErr, "23514", "INSERT mismatched domain_family")
	if mismatchPG.ConstraintName != "fact_records_domain_family_matches_kind_chk" {
		t.Fatalf("mismatch ConstraintName = %q, want fact_records_domain_family_matches_kind_chk", mismatchPG.ConstraintName)
	}

	// (d) Unknown fact_kind with non-null domain_family fails with SQLSTATE 22023.
	unknownErr := insertFact("fact-unknown-nonnull", "unmapped.synthetic_kind", "cloud_infra")
	requireSQLState(t, unknownErr, "22023", "INSERT unknown fact_kind with non-null domain_family")

	// (e) UPDATE enforcing the same contract on a matching row, plus
	// UPDATE SET domain_family = NULL failing closed (23502 not-null on
	// a heap catalog, 23514 no-partition routing on the partitioned
	// baseline).
	if err := insertFact("fact-update-compat", "collector-aws-cloud.record", "cloud_infra"); err != nil {
		t.Fatalf("INSERT fact-update-compat failed: %v", err)
	}
	_, updateBadErr := db.ExecContext(ctx, `
		UPDATE fact_records SET domain_family = 'code' WHERE fact_id = 'fact-update-compat'`)
	requireSQLState(t, updateBadErr, "23514", "UPDATE mismatched domain_family")
	_, updateNullErr := db.ExecContext(ctx, `
		UPDATE fact_records SET domain_family = NULL WHERE fact_id = 'fact-update-compat'`)
	updateNullPG := requireSQLStateAny(t, updateNullErr, "UPDATE domain_family = NULL", "23502", "23514")
	if updateNullPG.Code == "23502" && (updateNullPG.TableName != "fact_records" || updateNullPG.ColumnName != "domain_family") {
		t.Fatalf("NULL update error = (table=%q, column=%q), want (fact_records, domain_family)",
			updateNullPG.TableName, updateNullPG.ColumnName)
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE fact_records SET domain_family = 'cloud_infra' WHERE fact_id = 'fact-update-compat'`,
	); err != nil {
		t.Fatalf("UPDATE matching domain_family failed: %v", err)
	}

	// 6. Prove the baseline bootstrap is idempotent when re-applied and
	// preserves the kind mapping and CHECK enforcement.
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("re-applying bootstrap failed: %v", err)
	}
	var scFamily string
	if err := db.QueryRowContext(ctx, `SELECT fact_domain_family('security_alert.scanning_coverage')`).Scan(&scFamily); err != nil {
		t.Fatalf("fact_domain_family(security_alert.scanning_coverage) after replay error = %v", err)
	}
	if scFamily != "supply_chain" {
		t.Fatalf("fact_domain_family(security_alert.scanning_coverage) after replay = %q, want supply_chain", scFamily)
	}
	mismatchAfterReapply := insertFact("fact-mismatch-after-reapply", "collector-aws-cloud.record", "code")
	requireSQLState(t, mismatchAfterReapply, "23514", "INSERT mismatched domain_family after bootstrap replay")
}
