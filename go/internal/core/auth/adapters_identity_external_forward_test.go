// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/local"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// externalProvisionRecordingDB is a transactional fake for the identity store
// behind the adapter. It answers the provisioning statements by shape and
// records every statement's arguments, so a test can prove the adapter forwards
// each field and picks the right provider source.
type externalProvisionRecordingDB struct {
	membershipRows int
	effectiveRoles int
	statements     []externalProvisionRecordedStatement
}

type externalProvisionRecordedStatement struct {
	query string
	args  []any
}

type externalProvisionRecordingRows struct {
	values []any
	read   bool
}

func (r *externalProvisionRecordingRows) Next() bool {
	if r.values == nil || r.read {
		return false
	}
	r.read = true
	return true
}

func (r *externalProvisionRecordingRows) Scan(dest ...any) error {
	for i, target := range dest {
		switch d := target.(type) {
		case *string:
			*d = r.values[i].(string)
		case *bool:
			*d = r.values[i].(bool)
		case *int:
			*d = r.values[i].(int)
		}
	}
	return nil
}

func (r *externalProvisionRecordingRows) Err() error   { return nil }
func (r *externalProvisionRecordingRows) Close() error { return nil }

type externalProvisionResult struct{}

func (externalProvisionResult) LastInsertId() (int64, error) { return 0, nil }
func (externalProvisionResult) RowsAffected() (int64, error) { return 1, nil }

func (f *externalProvisionRecordingDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.statements = append(f.statements, externalProvisionRecordedStatement{query: query, args: args})
	return externalProvisionResult{}, nil
}

func (f *externalProvisionRecordingDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.statements = append(f.statements, externalProvisionRecordedStatement{query: query, args: args})
	switch {
	case strings.Contains(query, "FROM identity_users"):
		return &externalProvisionRecordingRows{values: []any{"user-durable", true}}, nil
	case strings.Contains(query, "INSERT INTO identity_tenant_memberships"):
		if f.membershipRows == 0 {
			return &externalProvisionRecordingRows{}, nil
		}
		return &externalProvisionRecordingRows{values: []any{1}}, nil
	case strings.Contains(query, "SELECT COUNT(*)"):
		return &externalProvisionRecordingRows{values: []any{f.effectiveRoles}}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func (f *externalProvisionRecordingDB) Begin(context.Context) (db.Transaction, error) {
	return externalProvisionRecordingTx{f}, nil
}

type externalProvisionRecordingTx struct{ *externalProvisionRecordingDB }

func (externalProvisionRecordingTx) Commit() error   { return nil }
func (externalProvisionRecordingTx) Rollback() error { return nil }

func (f *externalProvisionRecordingDB) statementWithArgs(fragment string) []any {
	for _, s := range f.statements {
		if strings.Contains(s.query, fragment) {
			return s.args
		}
	}
	return nil
}

func TestEnsureExternalIdentityUserForwardsFieldsAndSourcePerProvider(t *testing.T) {
	t.Parallel()
	observed := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		class      string
		wantSource pgstatus.ExternalIdentitySource
	}{
		{local.SubjectClassExternalGitHubUser, pgstatus.ExternalIdentitySourceGitHub},
		{local.SubjectClassExternalOIDCUser, pgstatus.ExternalIdentitySourceOIDC},
	}
	for _, tc := range cases {
		t.Run(tc.class, func(t *testing.T) {
			t.Parallel()
			fake := &externalProvisionRecordingDB{membershipRows: 1, effectiveRoles: 1}
			adapter := &corePostgresLocalIdentityAdapter{store: pgstatus.NewIdentitySubjectStore(fake)}
			userID, err := adapter.EnsureExternalIdentityUser(context.Background(), local.ExternalIdentityProvision{
				NewUserID: "user-candidate", TenantID: "tenant-1", WorkspaceID: "workspace-1",
				SubjectIDHash: "sha256:subject", SubjectClass: tc.class, PolicyRevisionHash: "sha256:policy",
				RoleIDs: []string{"developer"}, ObservedAt: observed,
			})
			if err != nil || userID != "user-durable" {
				t.Fatalf("EnsureExternalIdentityUser() = (%q, %v), want (user-durable, nil)", userID, err)
			}
			membership := fake.statementWithArgs("INSERT INTO identity_tenant_memberships")
			if len(membership) != 6 || membership[0] != "tenant-1" || membership[1] != "workspace-1" ||
				membership[2] != "user-durable" || membership[3] != string(tc.wantSource) ||
				membership[4] != "sha256:policy" || membership[5] != observed {
				t.Fatalf("membership args = %#v, want the forwarded fields with source %s", membership, tc.wantSource)
			}
			roles := fake.statementWithArgs("INSERT INTO identity_membership_roles")
			if len(roles) != 7 || roles[3] != string(tc.wantSource) {
				t.Fatalf("role args = %#v, want assignment source %s", roles, tc.wantSource)
			}
			if got, _ := roles[6].([]string); len(got) != 1 || got[0] != "developer" {
				t.Fatalf("role ids = %#v, want [developer]", roles[6])
			}
			if lock := fake.statementWithArgs("pg_advisory_xact_lock"); len(lock) == 0 || !strings.Contains(lock[0].(string), "sha256:subject") {
				t.Fatalf("lock args = %#v, want the subject hash forwarded", lock)
			}
		})
	}
}

func TestEnsureExternalIdentityUserTranslatesStoreRefusalsToHandlerSentinels(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		db      *externalProvisionRecordingDB
		want    error
		wantRaw error
	}{
		{"inactive membership", &externalProvisionRecordingDB{membershipRows: 0, effectiveRoles: 1}, local.ErrExternalIdentityInactive, pgstatus.ErrExternalIdentityInactive},
		{"no durable roles", &externalProvisionRecordingDB{membershipRows: 1, effectiveRoles: 0}, local.ErrExternalIdentityNoDurableRoles, pgstatus.ErrExternalIdentityNoDurableRoles},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			adapter := &corePostgresLocalIdentityAdapter{store: pgstatus.NewIdentitySubjectStore(tc.db)}
			_, err := adapter.EnsureExternalIdentityUser(context.Background(), local.ExternalIdentityProvision{
				NewUserID: "user-candidate", TenantID: "tenant-1", WorkspaceID: "workspace-1",
				SubjectIDHash: "sha256:subject", SubjectClass: local.SubjectClassExternalGitHubUser,
				PolicyRevisionHash: "sha256:policy", RoleIDs: []string{"developer"}, ObservedAt: time.Now(),
			})
			if !errors.Is(err, tc.want) || !errors.Is(err, tc.wantRaw) {
				t.Fatalf("error = %v, want both the handler and store sentinels reachable", err)
			}
		})
	}
}
