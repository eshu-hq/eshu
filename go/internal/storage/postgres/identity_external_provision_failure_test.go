// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// externalProvisionFaultDB wraps externalProvisionFakeDB and injects a failure
// at one named statement, so every error branch of EnsureExternalIdentityUser
// is driven through the production code path. Statements are keyed by their
// query constant.
type externalProvisionFaultDB struct {
	*externalProvisionFakeDB
	execErr      map[string]error
	insertResult sql.Result
	queryErr     map[string]error
	emptyRows    map[string]bool
	scanErr      map[string]error
	rowsErr      map[string]error
	commitErr    error
}

type externalProvisionFaultRows struct {
	db.Rows
	scanErr error
	err     error
}

func (r externalProvisionFaultRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	return r.Rows.Scan(dest...)
}

func (r externalProvisionFaultRows) Err() error { return r.err }

func (f *externalProvisionFaultDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := f.execErr[query]; err != nil {
		f.record(query, args)
		return nil, err
	}
	if query == insertExternalIdentityUserQuery && f.insertResult != nil {
		f.record(query, args)
		return f.insertResult, nil
	}
	return f.externalProvisionFakeDB.ExecContext(ctx, query, args...)
}

func (f *externalProvisionFaultDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if err := f.queryErr[query]; err != nil {
		f.record(query, args)
		return nil, err
	}
	rows, err := f.externalProvisionFakeDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if f.emptyRows[query] {
		rows = &scalarRows{}
	}
	return externalProvisionFaultRows{Rows: rows, scanErr: f.scanErr[query], err: f.rowsErr[query]}, nil
}

func (f *externalProvisionFaultDB) Begin(context.Context) (db.Transaction, error) {
	return &externalProvisionFaultTx{f: f}, nil
}

type externalProvisionFaultTx struct{ f *externalProvisionFaultDB }

func (t *externalProvisionFaultTx) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return t.f.ExecContext(ctx, q, a...)
}

func (t *externalProvisionFaultTx) QueryContext(ctx context.Context, q string, a ...any) (db.Rows, error) {
	return t.f.QueryContext(ctx, q, a...)
}

func (t *externalProvisionFaultTx) Commit() error {
	if t.f.commitErr != nil {
		return t.f.commitErr
	}
	t.f.committed = true
	return nil
}

func (t *externalProvisionFaultTx) Rollback() error { t.f.rolledBack = true; return nil }

func newExternalProvisionFaultDB() *externalProvisionFaultDB {
	return &externalProvisionFaultDB{
		externalProvisionFakeDB: &externalProvisionFakeDB{
			existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 1,
		},
		execErr:   map[string]error{},
		queryErr:  map[string]error{},
		emptyRows: map[string]bool{},
		scanErr:   map[string]error{},
		rowsErr:   map[string]error{},
	}
}

func TestEnsureExternalIdentityUserSurfacesEveryStatementFailure(t *testing.T) {
	t.Parallel()
	boom := errors.New("injected statement failure")
	cases := []struct {
		name  string
		setup func(*externalProvisionFaultDB)
	}{
		{"lock exec", func(f *externalProvisionFaultDB) { f.execErr[externalIdentityProvisionLockQuery] = boom }},
		{"insert user exec", func(f *externalProvisionFaultDB) { f.execErr[insertExternalIdentityUserQuery] = boom }},
		{"select user query", func(f *externalProvisionFaultDB) { f.queryErr[selectExternalIdentityUserQuery] = boom }},
		{"select user scan", func(f *externalProvisionFaultDB) { f.scanErr[selectExternalIdentityUserQuery] = boom }},
		{"select user rows error", func(f *externalProvisionFaultDB) { f.rowsErr[selectExternalIdentityUserQuery] = boom }},
		{"select user empty with rows error", func(f *externalProvisionFaultDB) {
			f.emptyRows[selectExternalIdentityUserQuery] = true
			f.rowsErr[selectExternalIdentityUserQuery] = boom
		}},
		{"membership query", func(f *externalProvisionFaultDB) { f.queryErr[upsertExternalIdentityMembershipQuery] = boom }},
		{"membership rows error after row", func(f *externalProvisionFaultDB) { f.rowsErr[upsertExternalIdentityMembershipQuery] = boom }},
		{"membership empty with rows error", func(f *externalProvisionFaultDB) {
			f.emptyRows[upsertExternalIdentityMembershipQuery] = true
			f.rowsErr[upsertExternalIdentityMembershipQuery] = boom
		}},
		{"role upsert exec", func(f *externalProvisionFaultDB) { f.execErr[upsertExternalIdentityRolesQuery] = boom }},
		{"stale role revoke exec", func(f *externalProvisionFaultDB) { f.execErr[revokeStaleExternalIdentityRolesQuery] = boom }},
		{"role count query", func(f *externalProvisionFaultDB) { f.queryErr[countExternalIdentityEffectiveRolesQuery] = boom }},
		{"role count scan", func(f *externalProvisionFaultDB) { f.scanErr[countExternalIdentityEffectiveRolesQuery] = boom }},
		{"role count rows error after row", func(f *externalProvisionFaultDB) { f.rowsErr[countExternalIdentityEffectiveRolesQuery] = boom }},
		{"role count empty with rows error", func(f *externalProvisionFaultDB) {
			f.emptyRows[countExternalIdentityEffectiveRolesQuery] = true
			f.rowsErr[countExternalIdentityEffectiveRolesQuery] = boom
		}},
		{"commit", func(f *externalProvisionFaultDB) { f.commitErr = boom }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newExternalProvisionFaultDB()
			tc.setup(fake)
			userID, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
			if !errors.Is(err, boom) {
				t.Fatalf("error = %v, want the injected cause reachable through errors.Is", err)
			}
			if userID != "" {
				t.Fatalf("userID = %q, want empty on a failed provision", userID)
			}
			if fake.committed || !fake.rolledBack {
				t.Fatalf("committed=%v rolledBack=%v, want rollback only", fake.committed, fake.rolledBack)
			}
		})
	}
}

// TestEnsureExternalIdentityUserEmptyReadbackIsNotAnInactiveVerdict pins that a
// select or count that returns no row at all is an internal error, never one of
// the two refusal sentinels the handler turns into a 403.
func TestEnsureExternalIdentityUserEmptyReadbackIsNotAnInactiveVerdict(t *testing.T) {
	t.Parallel()
	for _, query := range []string{selectExternalIdentityUserQuery, countExternalIdentityEffectiveRolesQuery} {
		fake := newExternalProvisionFaultDB()
		fake.emptyRows[query] = true
		_, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
		if err == nil {
			t.Fatalf("empty readback of %.40q: error = nil, want an error", query)
		}
		if errors.Is(err, ErrExternalIdentityInactive) || errors.Is(err, ErrExternalIdentityNoDurableRoles) {
			t.Fatalf("empty readback of %.40q: error = %v, want a non-refusal internal error", query, err)
		}
		if fake.committed || !fake.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want rollback only", fake.committed, fake.rolledBack)
		}
	}
}

// TestEnsureExternalIdentityUserOIDCSourceIsAccepted runs the OIDC source
// through the production normalizer and statements without a DSN; the live gate
// proves the same path against Postgres.
func TestEnsureExternalIdentityUserOIDCSourceIsAccepted(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 1}
	provision := validExternalProvision()
	provision.Source = ExternalIdentitySourceOIDC
	userID, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), provision)
	if err != nil || userID != "user-new" {
		t.Fatalf("EnsureExternalIdentityUser() = (%q, %v), want (user-new, nil)", userID, err)
	}
	for _, statement := range fake.statements {
		switch statement.query {
		case upsertExternalIdentityMembershipQuery:
			if got := statement.args[3]; got != string(ExternalIdentitySourceOIDC) {
				t.Fatalf("membership source = %v, want %s", got, ExternalIdentitySourceOIDC)
			}
		case upsertExternalIdentityRolesQuery, revokeStaleExternalIdentityRolesQuery:
			if got := statement.args[3]; got != string(ExternalIdentitySourceOIDC) {
				t.Fatalf("role assignment source = %v, want %s", got, ExternalIdentitySourceOIDC)
			}
		}
	}
}

type externalProvisionResult struct {
	rows int64
	err  error
}

func (r externalProvisionResult) LastInsertId() (int64, error) { return 0, nil }
func (r externalProvisionResult) RowsAffected() (int64, error) { return r.rows, r.err }

// TestEnsureExternalIdentityUserLogsProvisionedOnlyWhenRowInserted pins the
// slog.InfoContext gate on insertExternalIdentityUserQuery RowsAffected() == (n>0, nil).
func TestEnsureExternalIdentityUserLogsProvisionedOnlyWhenRowInserted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  sql.Result
		wantLog bool
	}{
		{name: "row inserted", result: externalProvisionResult{rows: 1}, wantLog: true},
		{name: "existing row zero affected", result: externalProvisionResult{rows: 0}, wantLog: false},
		{name: "rows affected error", result: externalProvisionResult{rows: 1, err: errors.New("rows affected boom")}, wantLog: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, nil)
			})
			fake := newExternalProvisionFaultDB()
			fake.insertResult = tc.result
			if _, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision()); err != nil {
				t.Fatalf("EnsureExternalIdentityUser() error = %v", err)
			}
			gotLog := strings.Contains(buf.String(), "external identity user provisioned")
			if gotLog != tc.wantLog {
				t.Fatalf("logged = %v, want %v (output=%q)", gotLog, tc.wantLog, buf.String())
			}
		})
	}
}
