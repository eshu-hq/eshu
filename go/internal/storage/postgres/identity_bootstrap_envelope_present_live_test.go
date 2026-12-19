// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var envelopePresentRoleSeq atomic.Uint64

func requireEnvelopePresentLiveDSN(t *testing.T) string {
	t.Helper()
	dsn := setupSealLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12822 envelope_present least-privilege live Postgres proof")
	}
	return dsn
}

// envelopePresentRowState is the owner-side readback of one
// identity_bootstrap_credentials row for the #12822 least-privilege proof,
// including the stored generated column the restricted role gates on.
type envelopePresentRowState struct {
	SealedCredential string
	EnvelopePresent  bool
	ConsumedAt       sql.NullTime
	SetupCompletedAt sql.NullTime
}

// readEnvelopePresentRow reads the bootstrap row as the schema owner, so the
// test can verify ciphertext state the restricted role itself can never see.
func readEnvelopePresentRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	tenantID, workspaceID string,
) envelopePresentRowState {
	t.Helper()
	var state envelopePresentRowState
	row := db.QueryRowContext(ctx, `
SELECT sealed_credential, envelope_present, consumed_at, setup_completed_at
FROM identity_bootstrap_credentials
WHERE tenant_id = $1 AND workspace_id = $2
`, tenantID, workspaceID)
	if err := row.Scan(
		&state.SealedCredential,
		&state.EnvelopePresent,
		&state.ConsumedAt,
		&state.SetupCompletedAt,
	); err != nil {
		t.Fatalf("read identity_bootstrap_credentials row as owner: %v", err)
	}
	return state
}

// requireSQLState42501 fails unless err is a Postgres insufficient-privilege
// error (SQLSTATE 42501), the exact failure a role without
// SELECT (sealed_credential) must hit when it touches the ciphertext column.
func requireSQLState42501(t *testing.T, err error, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: error = nil, want SQLSTATE 42501", label)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: error %T (%v) is not *pgconn.PgError, want SQLSTATE 42501", label, err, err)
	}
	if pgErr.Code != "42501" {
		t.Fatalf("%s: SQLSTATE = %s (%v), want 42501", label, pgErr.Code, err)
	}
}

// createEnvelopePresentRestrictedRole creates the least-privilege login role
// for the #12822 proof: column-level SELECT on every identity_bootstrap_
// credentials column the login and reopen paths read except the ciphertext,
// and column-level UPDATE on the three columns those paths write. It proves
// the negative control (no SELECT on sealed_credential) before returning, so
// a grant that crept into the fixture fails loud instead of hiding the defect.
func createEnvelopePresentRestrictedRole(
	t *testing.T,
	ctx context.Context,
	ownerDB *sql.DB,
	schemaName string,
) string {
	t.Helper()
	role := fmt.Sprintf("envelope_present_proof_%d_%d", time.Now().UnixNano(), envelopePresentRoleSeq.Add(1))
	if _, err := ownerDB.ExecContext(ctx, `CREATE ROLE `+role+` NOLOGIN`); err != nil {
		t.Fatalf("CREATE ROLE %s: %v", role, err)
	}
	t.Cleanup(func() {
		_, _ = ownerDB.ExecContext(context.Background(), `DROP OWNED BY `+role)
		_, _ = ownerDB.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
	})
	for _, statement := range []string{
		`GRANT USAGE ON SCHEMA ` + schemaName + ` TO ` + role,
		`GRANT SELECT (tenant_id, workspace_id, subject_id_hash, consumed_at, setup_completed_at, envelope_present) ` +
			`ON identity_bootstrap_credentials TO ` + role,
		`GRANT UPDATE (sealed_credential, consumed_at, setup_completed_at) ` +
			`ON identity_bootstrap_credentials TO ` + role,
	} {
		if _, err := ownerDB.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	table := schemaName + ".identity_bootstrap_credentials"
	var sealedSelectable bool
	if err := ownerDB.QueryRowContext(ctx,
		`SELECT has_column_privilege($1, $2, 'sealed_credential', 'SELECT')`, role, table).
		Scan(&sealedSelectable); err != nil {
		t.Fatalf("has_column_privilege(sealed_credential, SELECT): %v", err)
	}
	if sealedSelectable {
		t.Fatalf("restricted role %s holds SELECT (sealed_credential); the fixture must grant none", role)
	}
	var envelopeSelectable bool
	if err := ownerDB.QueryRowContext(ctx,
		`SELECT has_column_privilege($1, $2, 'envelope_present', 'SELECT')`, role, table).
		Scan(&envelopeSelectable); err != nil {
		t.Fatalf("has_column_privilege(envelope_present, SELECT): %v", err)
	}
	if !envelopeSelectable {
		t.Fatalf("restricted role %s lacks SELECT (envelope_present); the grant did not apply", role)
	}
	return role
}

// openEnvelopePresentRestrictedStore returns a store pinned to one connection
// running as the restricted role (SET ROLE on a single-conn pool), mirroring
// the least-privilege posture a login-only database role runs under. It also
// returns the pinned handle so the test can run the direct ciphertext-read
// negative control on the same restricted session.
func openEnvelopePresentRestrictedStore(
	t *testing.T,
	ctx context.Context,
	dsn, schemaName, role string,
) (*IdentitySubjectStore, *sql.DB) {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open restricted postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set restricted search_path: %v", err)
	}
	if _, err := db.ExecContext(ctx, "SET ROLE "+role); err != nil {
		t.Fatalf("set restricted role: %v", err)
	}
	var currentRole string
	if err := db.QueryRowContext(ctx, `SELECT current_user`).Scan(&currentRole); err != nil {
		t.Fatalf("read restricted current_user: %v", err)
	}
	if currentRole != role {
		t.Fatalf("restricted current_user = %q, want %q (SET ROLE did not pin)", currentRole, role)
	}
	return NewIdentitySubjectStore(SQLDB{DB: db}), db
}

// TestIdentityBootstrapEnvelopePresentLeastPrivilegeLive proves on live
// PostgreSQL 18 (#12822) that the login-role statements no longer read the
// ciphertext column: a non-superuser role with no SELECT (sealed_credential)
// privilege — only SELECT on (tenant_id, workspace_id, subject_id_hash,
// consumed_at, setup_completed_at, envelope_present) and UPDATE on
// (sealed_credential, consumed_at, setup_completed_at) — can consume the
// bootstrap envelope on first login and reopen setup, while a direct read of
// sealed_credential is refused with SQLSTATE 42501. It also pins
// envelope_present as a STORED generated column (attgenerated = 's'), because
// PG18's VIRTUAL default would recompute it from sealed_credential on every
// read and silently reintroduce the privilege requirement this removes.
func TestIdentityBootstrapEnvelopePresentLeastPrivilegeLive(t *testing.T) {
	dsn := requireEnvelopePresentLiveDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ownerDB, schemaName := openBootstrapCredentialSchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Truncate(time.Millisecond)
	const (
		tenantID      = "tenant-envelope-present"
		workspaceID   = "workspace-envelope-present"
		userID        = "user-envelope-present"
		subjectIDHash = "sha256:subject-envelope-present"
		usernameHash  = "sha256:username-envelope-present"
	)
	seedLiveSetupSealFixture(t, ctx, ownerDB, tenantID, workspaceID, userID, subjectIDHash, usernameHash, now)

	// Re-apply migration 533 on the populated table to prove ADD COLUMN IF NOT
	// EXISTS stays idempotent without disturbing the existing row.
	if _, err := ownerDB.ExecContext(ctx, MigrationSQL("identity_bootstrap_envelope_present")); err != nil {
		t.Fatalf("re-apply migration 533 on populated table: %v", err)
	}

	var attgenerated string
	if err := ownerDB.QueryRowContext(ctx, `
SELECT a.attgenerated
FROM pg_attribute AS a
JOIN pg_class AS c ON c.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = 'identity_bootstrap_credentials' AND a.attname = 'envelope_present'
`, schemaName).Scan(&attgenerated); err != nil {
		t.Fatalf("read pg_attribute.attgenerated for envelope_present: %v", err)
	}
	if attgenerated != "s" {
		t.Fatalf("envelope_present attgenerated = %q, want %q (STORED)", attgenerated, "s")
	}

	role := createEnvelopePresentRestrictedRole(t, ctx, ownerDB, schemaName)
	restricted, restrictedDB := openEnvelopePresentRestrictedStore(t, ctx, dsn, schemaName, role)

	row := readEnvelopePresentRow(t, ctx, ownerDB, tenantID, workspaceID)
	if row.SealedCredential == "" || !row.EnvelopePresent {
		t.Fatalf("seeded row = %+v, want ciphertext present with envelope_present=true", row)
	}

	// Negative control: the restricted role can never read the ciphertext.
	var leaked string
	err := restrictedDB.QueryRowContext(ctx,
		`SELECT sealed_credential FROM identity_bootstrap_credentials WHERE tenant_id = $1 AND workspace_id = $2`,
		tenantID, workspaceID).Scan(&leaked)
	requireSQLState42501(t, err, "direct SELECT sealed_credential as restricted role")

	// Positive consume: first login destroys the envelope and seals setup
	// without ever reading sealed_credential.
	consumedAt := now.Add(time.Second)
	consumed, err := restricted.ConsumeBootstrapCredential(ctx, tenantID, workspaceID, subjectIDHash, consumedAt)
	if err != nil {
		t.Fatalf("ConsumeBootstrapCredential() as restricted role error = %v", err)
	}
	if !consumed {
		t.Fatal("ConsumeBootstrapCredential() as restricted role = false, want true")
	}
	row = readEnvelopePresentRow(t, ctx, ownerDB, tenantID, workspaceID)
	if row.SealedCredential != "" || row.EnvelopePresent || !row.ConsumedAt.Valid || !row.SetupCompletedAt.Valid {
		t.Fatalf("after restricted consume row = %+v, want sealed_credential='', envelope_present=false, consumed_at and setup_completed_at set", row)
	}

	// Reopen with an empty envelope clears consumed_at and setup_completed_at
	// under the same restricted role.
	if err := restricted.ReopenSetup(ctx, tenantID, workspaceID); err != nil {
		t.Fatalf("ReopenSetup() as restricted role (empty envelope) error = %v", err)
	}
	row = readEnvelopePresentRow(t, ctx, ownerDB, tenantID, workspaceID)
	if row.SealedCredential != "" || row.EnvelopePresent || row.ConsumedAt.Valid || row.SetupCompletedAt.Valid {
		t.Fatalf("after restricted reopen (empty envelope) row = %+v, want consumed_at and setup_completed_at NULL", row)
	}

	// Negative consume after reopen: a normal owner login with no envelope
	// left must stay a no-op and never silently re-seal setup.
	consumed, err = restricted.ConsumeBootstrapCredential(ctx, tenantID, workspaceID, subjectIDHash, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("ConsumeBootstrapCredential() after reopen as restricted role error = %v", err)
	}
	if consumed {
		t.Fatal("ConsumeBootstrapCredential() after reopen = true, want false (empty envelope is a no-op)")
	}
	row = readEnvelopePresentRow(t, ctx, ownerDB, tenantID, workspaceID)
	if row.ConsumedAt.Valid || row.SetupCompletedAt.Valid {
		t.Fatalf("after no-op consume row = %+v, want consumed_at and setup_completed_at still NULL", row)
	}

	// Reopen with ciphertext present preserves consumed_at, so a consumed
	// envelope can never become retrievable again through reopen.
	restoredAt := now.Add(3 * time.Second)
	if _, err := ownerDB.ExecContext(ctx, `
UPDATE identity_bootstrap_credentials
SET sealed_credential = 'ESK1.key1.nonce.restored-ciphertext', consumed_at = $3, setup_completed_at = $3
WHERE tenant_id = $1 AND workspace_id = $2
`, tenantID, workspaceID, restoredAt); err != nil {
		t.Fatalf("restore ciphertext-present consumed row as owner: %v", err)
	}
	if err := restricted.ReopenSetup(ctx, tenantID, workspaceID); err != nil {
		t.Fatalf("ReopenSetup() as restricted role (ciphertext present) error = %v", err)
	}
	row = readEnvelopePresentRow(t, ctx, ownerDB, tenantID, workspaceID)
	if row.SealedCredential == "" || !row.EnvelopePresent || !row.ConsumedAt.Valid || row.SetupCompletedAt.Valid {
		t.Fatalf("after restricted reopen (ciphertext present) row = %+v, want envelope_present=true, consumed_at preserved, setup_completed_at NULL", row)
	}
}
