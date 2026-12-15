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

// legacyAndUnregisteredDomainFamilyKinds enumerates every non-registry kind
// mapped by facts.DomainFamilyForFactKind (legacy git/code/parser kinds,
// legacy crossplane_* kinds, extracted eshu-collector-aws-cloud satellite
// kinds, and unregistered reducer-emitted kinds). Combined with
// facts.FactKindRegistry() this covers 100% of the 267-kind contract.
var legacyAndUnregisteredDomainFamilyKinds = []string{
	// code (legacy & unregistered parser/code-intelligence kinds)
	"fileFact",
	"repositoryFact",
	"content",
	"content_entity",
	"content_entityFact",
	"parsed_file_data",
	"shared_followup",
	"code_dataflow_scanned",
	"code_dataflow_function",
	"code_function_summary",
	"code_function_source",
	"code_taint_evidence",
	"code_interproc_evidence",

	// cloud_infra (legacy crossplane_* + extracted collector-aws-cloud.* satellite)
	"crossplane_claim",
	"crossplane_claims",
	"crossplane_composition",
	"crossplane_compositions",
	"crossplane_resource",
	"crossplane_xrd",
	"crossplane_xrds",
	"collector-aws-cloud.record",
	"collector-aws-cloud.snapshot",
	"collector-aws-cloud.warning",

	// reducer_derived (unregistered reducer-emitted kinds)
	"reducer_ci_cd_run_correlation",
	"reducer_cloud_resource_identity",
	"reducer_container_image_identity",
	"reducer_eshu_search_document",
	"reducer_file_reachability_digest",
	"reducer_incident_repository_correlation",
	"reducer_kubernetes_correlation",
	"reducer_observability_coverage_correlation",
	"reducer_platform_materialization",
	"reducer_sbom_attestation_attachment",
	"reducer_secrets_iam_identity_trust_chain",
	"reducer_secrets_iam_posture_gap",
	"reducer_secrets_iam_privilege_posture_observation",
	"reducer_secrets_iam_secret_access_path",
	"reducer_secrets_iam_vault_cloud_bridge",
	"reducer_security_alert_reconciliation",
	"reducer_service_catalog_correlation",
	"reducer_workload_identity",
}

func openFactDomainFamilyLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR1 live PG18 parity proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "domain_family_506", func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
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
// (and additive updates such as #12858 migration 508) on live PostgreSQL 18:
//  1. 100% Go<->SQL parity across all 226 registered + 41 legacy/satellite/
//     unregistered kinds (including whitespace trimming and exact closed-set
//     equality against the latest fact_domain_family migration's CASE
//     branches), plus pg_proc metadata (IMMUTABLE, PARALLEL SAFE, non-STRICT).
//  2. Fail-closed parity on NULL, blank, whitespace, and unknown kinds in both
//     Go (ErrUnknownFactDomainFamily) and SQL (SQLSTATE 22023).
//  3. Metadata-only CHECK constraint fact_records_domain_family_matches_kind_chk
//     (NOT VALID) allows NULL domain_family (old-binary compatibility), accepts
//     matching domain_family, rejects mismatched domain_family with SQLSTATE
//     23514, and rejects unknown fact_kind with non-null domain_family with
//     SQLSTATE 22023 on both INSERT and UPDATE.
//  4. Re-applying migrations 506 and 508 in order is idempotent with zero error.
func TestFactDomainFamilySQLParityAndConstraintLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)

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

	// 2. Build the full 267-kind union (226 registered + 41 legacy/satellite/unregistered)
	// and verify exact closed-set equality with migration 508's SQL CASE branches.
	expectedSet := make(map[string]struct{}, len(facts.FactKindRegistry())+len(legacyAndUnregisteredDomainFamilyKinds))
	for _, entry := range facts.FactKindRegistry() {
		expectedSet[entry.Kind] = struct{}{}
	}
	for _, kind := range legacyAndUnregisteredDomainFamilyKinds {
		expectedSet[kind] = struct{}{}
	}
	allKinds := make([]string, 0, len(expectedSet))
	for kind := range expectedSet {
		allKinds = append(allKinds, kind)
	}
	slices.Sort(allKinds)

	migration506SQL := postgres.MigrationSQL("fact_records_domain_family_additive")
	migration508SQL := postgres.MigrationSQL("fact_domain_family_cloudtrail_activity_summary")
	sqlKinds := extractSQLMappedKinds(t, migration508SQL)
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
	for _, raw := range []string{"  collector-aws-cloud.record  ", "\tshared_followup\n", " \rfile\t "} {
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

	invalidKinds := []string{
		"",
		"   ",
		"\t\n\r",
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

	// 5. Verify CHECK constraint catalog state (NOT VALID) and runtime enforcement.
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
	if contype != "c" || convalidated {
		t.Fatalf("constraint state = (contype=%q, convalidated=%v), want ('c', false)", contype, convalidated)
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

	// (a) NULL domain_family succeeds (backward compatibility with old binaries).
	if err := insertFact("fact-null-compat", "collector-aws-cloud.record", nil); err != nil {
		t.Fatalf("INSERT with domain_family = NULL failed: %v", err)
	}
	var storedFamily sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT domain_family FROM fact_records WHERE fact_id = 'fact-null-compat'`).Scan(&storedFamily); err != nil {
		t.Fatalf("read back fact-null-compat: %v", err)
	}
	if storedFamily.Valid {
		t.Fatalf("fact-null-compat domain_family = %q, want NULL", storedFamily.String)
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

	// (e) UPDATE enforcing the same contract on a pre-backfill NULL row.
	_, updateBadErr := db.ExecContext(ctx, `
		UPDATE fact_records SET domain_family = 'code' WHERE fact_id = 'fact-null-compat'`)
	requireSQLState(t, updateBadErr, "23514", "UPDATE mismatched domain_family")
	if _, err := db.ExecContext(ctx, `
		UPDATE fact_records SET domain_family = 'cloud_infra' WHERE fact_id = 'fact-null-compat'`,
	); err != nil {
		t.Fatalf("UPDATE matching domain_family failed: %v", err)
	}

	// 6. Prove migrations 506 and 508 are idempotent when re-applied in order
	// and preserve the 267-kind mapping and CHECK enforcement.
	if _, err := db.ExecContext(ctx, migration506SQL); err != nil {
		t.Fatalf("re-applying migration 506 failed: %v", err)
	}
	if _, err := db.ExecContext(ctx, migration508SQL); err != nil {
		t.Fatalf("re-applying migration 508 failed: %v", err)
	}
	var ctFamily string
	if err := db.QueryRowContext(ctx, `SELECT fact_domain_family('aws_cloudtrail_activity_summary')`).Scan(&ctFamily); err != nil {
		t.Fatalf("fact_domain_family(aws_cloudtrail_activity_summary) after replay error = %v", err)
	}
	if ctFamily != "cloud_infra" {
		t.Fatalf("fact_domain_family(aws_cloudtrail_activity_summary) after replay = %q, want cloud_infra", ctFamily)
	}
	mismatchAfterReapply := insertFact("fact-mismatch-after-reapply", "collector-aws-cloud.record", "code")
	requireSQLState(t, mismatchAfterReapply, "23514", "INSERT mismatched domain_family after migration 506+508 replay")
}
