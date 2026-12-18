// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestCodeContentReaderRoleLive provisions exactly the CodeContentReadGrants
// role (no probe grants, no extras: createGrantRole renders only the
// manifest) and runs the readiness-gated reads as it. The direct helper
// call proves EXECUTE on eshu_content_substring_indexes_valid, the outer
// readiness call proves EXECUTE on eshu_require_content_substring_indexes_ready
// plus SELECT on content_substring_index_state in one statement, the gated
// SELECT mirrors the reader call sites (a readiness WHERE over
// content_entities, as in content_reader_structural_inventory.go,
// content_reader_entity_names.go, and content_reader_search_page.go), and
// the store reads drive the same SQL through NewCodeContentReader. It also
// pins the explicit fact_records column grants (including domain_family, linked
// to production content_reader_*.go SQL by
// TestCodeContentReadGrantsMatchesFactRecordsSQL) and proves dropping
// domain_family fails closed with SQLSTATE 42501. The dropped state-table row
// proves load-bearing by failing with SQLSTATE 42501. The dropped helper row
// proves load-bearing through the grant
// catalog instead of a denial: PostgreSQL grants EXECUTE on new functions
// to PUBLIC by default and no migration revokes it here, so execution
// succeeds either way and a 42501 probe cannot distinguish the rows. The
// manifest still names the helper explicitly, matching the pre-existing
// outer-function row under the same default: a host that hardens PUBLIC
// must not break the satellite, and role_routine_grants pins the explicit
// grant either way.
//
// The outer readiness call and the gated reads tolerate SQLSTATE 55000:
// while a deferred trigram bootstrap is unfinished the function raises
// instead of returning true, and that raise still proves the grant chain
// held (a missing grant fails first, with 42501).
//
// It needs a database already bootstrapped by core at the pinned parent
// commit and the disposable opt-in; see openLiveConsumer.
func TestCodeContentReaderRoleLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	grants := coreserve.CodeContentReadGrants()
	role := createGrantRole(ctx, t, c.admin, grants)
	pool := boundedRolePool(ctx, t, c.cfg, role, c.logger)

	var valid bool
	if err := pool.QueryRowContext(ctx, `SELECT eshu_content_substring_indexes_valid()`).Scan(&valid); err != nil {
		t.Fatalf("eshu_content_substring_indexes_valid() as the manifest role = %v; want a boolean", err)
	}

	var ready bool
	err := pool.QueryRowContext(ctx, `SELECT eshu_require_content_substring_indexes_ready()`).Scan(&ready)
	assertReadinessOutcome(t, err, ready, "readiness call")

	gated := `SELECT entity_id FROM content_entities WHERE eshu_require_content_substring_indexes_ready() LIMIT 1`
	rows, err := pool.QueryContext(ctx, gated)
	if err == nil {
		_ = rows.Close()
		err = rows.Err()
	}
	assertReadinessOutcome(t, err, true, "gated content_entities read")

	store := coreserve.NewCodeContentReader(pool, nil)
	if store == nil {
		t.Fatal("NewCodeContentReader(role pool) = nil; want a store")
	}
	if _, err := store.SearchFileContentAnyRepo(ctx, "zzz-no-such-token-coreserve-role", 5); err != nil {
		assertNoInsufficientPrivilege(t, err, "SearchFileContentAnyRepo")
	}
	if _, err := store.SearchEntityContentAnyRepo(ctx, "zzz-no-such-token-coreserve-role", 5); err != nil {
		assertNoInsufficientPrivilege(t, err, "SearchEntityContentAnyRepo")
	}
	dcRows, dcErr := pool.QueryContext(ctx,
		`SELECT payload->>'callee_entity_id' FROM shared_projection_intents WHERE repository_id = $1 AND projection_domain = 'code_calls' AND completed_at IS NOT NULL LIMIT 1`,
		"repo:zzz-no-such-coreserve-role",
	)
	if dcErr == nil {
		_ = dcRows.Close()
		dcErr = dcRows.Err()
	}
	if dcErr != nil {
		assertNoInsufficientPrivilege(t, dcErr, "shared_projection_intents dead-code read")
	}
	frRows, frErr := pool.QueryContext(ctx,
		`SELECT payload->>'relative_path' FROM fact_records WHERE fact_kind = 'file' AND domain_family = 'code' AND payload->>'repo_id' = $1 LIMIT 1`,
		"repo:zzz-no-such-coreserve-role",
	)
	if frErr == nil {
		_ = frRows.Close()
		frErr = frRows.Err()
	}
	if frErr != nil {
		assertNoInsufficientPrivilege(t, frErr, "fact_records domain_family read")
	}

	// The manifest materializes as explicit grants, not via PUBLIC: the
	// catalog pins an explicit EXECUTE on each readiness-chain function
	// and an explicit column SELECT on the state table for exactly this
	// role.
	assertExplicitFunctionGrant(t, c, role, "eshu_require_content_substring_indexes_ready")
	assertExplicitFunctionGrant(t, c, role, "eshu_content_substring_indexes_valid")
	assertExplicitColumnGrants(t, c, role, "content_substring_index_state", []string{"singleton", "state"})
	assertExplicitColumnGrants(t, c, role, "fact_records", wantCodeContentColumns["fact_records"])
	assertExplicitColumnGrants(t, c, role, "shared_projection_intents", wantCodeContentColumns["shared_projection_intents"])

	noDomainFamilyPool := boundedRolePool(ctx, t, c.cfg, createGrantRole(ctx, t, c.admin, dropGrantColumn(t, grants, "fact_records", "domain_family")), c.logger)
	ndfRows, ndfErr := noDomainFamilyPool.QueryContext(ctx,
		`SELECT payload->>'relative_path' FROM fact_records WHERE fact_kind = 'file' AND domain_family = 'code' AND payload->>'repo_id' = $1 LIMIT 1`,
		"repo:zzz-no-such-coreserve-role",
	)
	if ndfErr == nil {
		_ = ndfRows.Close()
		ndfErr = ndfRows.Err()
	}
	requireSQLState(t, ndfErr, "42501", "fact_records read without domain_family")

	// Without the state-table row the readiness call and the gated read
	// fail closed with SQLSTATE 42501: tables grant nothing to PUBLIC,
	// so this row is schema-enforced, not just explicit.
	noStatePool := boundedRolePool(ctx, t, c.cfg, createGrantRole(ctx, t, c.admin, withoutGrantRow(t, grants, "content_substring_index_state")), c.logger)
	var got bool
	err = noStatePool.QueryRowContext(ctx, `SELECT eshu_require_content_substring_indexes_ready()`).Scan(&got)
	requireSQLState(t, err, "42501", "readiness call without the state-table row")
	gatedRows, gatedErr := noStatePool.QueryContext(ctx, gated)
	if gatedErr == nil {
		_ = gatedRows.Close()
		gatedErr = gatedRows.Err()
	}
	requireSQLState(t, gatedErr, "42501", "gated read without the state-table row")

	// Without the helper row the explicit grant is gone from the catalog
	// while execution still succeeds through the default PUBLIC grant:
	// that is why this row is pinned in role_routine_grants above
	// instead of by a denial.
	noHelperRole := createGrantRole(ctx, t, c.admin, withoutGrantRow(t, grants, "eshu_content_substring_indexes_valid"))
	assertMissingFunctionGrant(t, c, noHelperRole, "eshu_content_substring_indexes_valid")
	noHelperPool := boundedRolePool(ctx, t, c.cfg, noHelperRole, c.logger)
	var helperValid bool
	if err := noHelperPool.QueryRowContext(ctx, `SELECT eshu_content_substring_indexes_valid()`).Scan(&helperValid); err != nil {
		t.Fatalf("helper call without the explicit row = %v; want success through the default PUBLIC grant (no migration revokes it)", err)
	}
}

// assertReadinessOutcome allows a readiness-gated statement to succeed or
// to raise the not-ready 55000, and fails on anything else (in particular
// 42501, which would mean the manifest role lacks a grant). A nil error
// must come with ready true: the function returns TRUE or raises, never
// false.
func assertReadinessOutcome(t *testing.T, err error, ready bool, what string) {
	t.Helper()
	if err == nil {
		if !ready {
			t.Fatalf("%s = false, nil; want true (the function returns TRUE or raises)", what)
		}
		return
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
		t.Fatalf("%s = %v; want nil or SQLSTATE 55000 under the manifest role", what, err)
	}
}

// assertNoInsufficientPrivilege fails only when err carries SQLSTATE 42501:
// any other outcome (nil, or the mapped not-ready sentinel) proves the
// manifest role held the grants the read needed.
func assertNoInsufficientPrivilege(t *testing.T, err error, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" {
		t.Fatalf("%s as the manifest role = %v; want no SQLSTATE 42501", what, err)
	}
}

// requireSQLState fails unless err carries the want SQLSTATE.
func requireSQLState(t *testing.T, err error, want, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != want {
		t.Fatalf("%s = %v; want SQLSTATE %s", what, err, want)
	}
}

// withoutGrantRow drops every manifest row naming table, copying the kept
// rows so the shared manifest stays intact.
func withoutGrantRow(t *testing.T, grants []coreserve.AdminMutationGrant, table string) []coreserve.AdminMutationGrant {
	t.Helper()
	kept := make([]coreserve.AdminMutationGrant, 0, len(grants))
	for _, g := range grants {
		if g.Table == table {
			continue
		}
		g.Columns = append([]string(nil), g.Columns...)
		kept = append(kept, g)
	}
	if len(kept) == len(grants) {
		t.Fatalf("no manifest row names %s; want to drop it", table)
	}
	return kept
}

// assertExplicitFunctionGrant fails unless role holds an explicit EXECUTE
// grant on the function: role_routine_grants names the grantee, so the
// PUBLIC default cannot satisfy it.
func assertExplicitFunctionGrant(t *testing.T, c *liveConsumer, role, function string) {
	t.Helper()
	var count int
	if err := c.admin.QueryRowContext(c.ctx, `SELECT count(*) FROM information_schema.role_routine_grants
		WHERE grantee = $1 AND routine_schema = 'public' AND routine_name = $2 AND privilege_type = 'EXECUTE'`, role, function).Scan(&count); err != nil {
		t.Fatalf("look up explicit EXECUTE on %s for %s: %v", function, role, err)
	}
	if count != 1 {
		t.Fatalf("explicit EXECUTE rows on %s for %s = %d; want 1 (the manifest row, not PUBLIC)", function, role, count)
	}
}

// assertMissingFunctionGrant fails when role holds an explicit EXECUTE
// grant on the function.
func assertMissingFunctionGrant(t *testing.T, c *liveConsumer, role, function string) {
	t.Helper()
	var count int
	if err := c.admin.QueryRowContext(c.ctx, `SELECT count(*) FROM information_schema.role_routine_grants
		WHERE grantee = $1 AND routine_schema = 'public' AND routine_name = $2 AND privilege_type = 'EXECUTE'`, role, function).Scan(&count); err != nil {
		t.Fatalf("look up explicit EXECUTE on %s for %s: %v", function, role, err)
	}
	if count != 0 {
		t.Fatalf("explicit EXECUTE rows on %s for %s = %d; want 0 (row dropped)", function, role, count)
	}
}

// assertExplicitColumnGrants fails unless role holds an explicit SELECT
// grant on exactly the want columns of table.
func assertExplicitColumnGrants(t *testing.T, c *liveConsumer, role, table string, want []string) {
	t.Helper()
	rows, err := c.admin.QueryContext(c.ctx, `SELECT column_name FROM information_schema.role_column_grants
		WHERE grantee = $1 AND table_schema = 'public' AND table_name = $2 AND privilege_type = 'SELECT' ORDER BY 1`, role, table)
	if err != nil {
		t.Fatalf("look up explicit SELECT on %s for %s: %v", table, role, err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatalf("scan explicit SELECT on %s: %v", table, err)
		}
		got = append(got, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read explicit SELECT on %s: %v", table, err)
	}
	if len(got) != len(want) {
		t.Fatalf("explicit SELECT columns on %s for %s = %v; want %v", table, role, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("explicit SELECT columns on %s for %s = %v; want %v", table, role, got, want)
		}
	}
}
