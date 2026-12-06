// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type samlPoolStubSpec struct {
	hasAdminRole bool
}

type samlPoolConnector struct {
	mu            sync.Mutex
	activeRows    int
	maxActiveRows int
	queries       []string
	spec          samlPoolStubSpec
}

func (c *samlPoolConnector) Connect(context.Context) (driver.Conn, error) {
	return &samlPoolConn{owner: c}, nil
}

func (c *samlPoolConnector) Driver() driver.Driver { return samlPoolDriver{owner: c} }

type samlPoolDriver struct{ owner *samlPoolConnector }

func (d samlPoolDriver) Open(string) (driver.Conn, error) {
	return &samlPoolConn{owner: d.owner}, nil
}

type samlPoolConn struct{ owner *samlPoolConnector }

func (c *samlPoolConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("samlPoolConn: Prepare unused")
}

func (c *samlPoolConn) Close() error { return nil }

func (c *samlPoolConn) Begin() (driver.Tx, error) {
	return nil, errors.New("samlPoolConn: Begin unused")
}

func (c *samlPoolConn) Ping(context.Context) error {
	return nil
}

func (c *samlPoolConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c *samlPoolConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.owner.mu.Lock()
	c.owner.queries = append(c.owner.queries, query)
	c.owner.activeRows++
	if c.owner.activeRows > c.owner.maxActiveRows {
		c.owner.maxActiveRows = c.owner.activeRows
	}
	c.owner.mu.Unlock()

	switch {
	case strings.Contains(query, "FROM identity_external_subjects es"):
		return &samlPoolRows{
			owner: c.owner,
			cols:  []string{"tenant_id", "workspace_id", "subject_id_hash", "policy_revision_hash", "user_id", "has_admin_role"},
			rows: [][]driver.Value{{
				"tenant_saml",
				"workspace_saml",
				"sha256:member-subject",
				"sha256:policy",
				"user_member",
				c.owner.spec.hasAdminRole,
			}},
		}, nil
	case strings.Contains(query, "FROM identity_membership_roles role_assignment"):
		return &samlPoolRows{
			owner: c.owner,
			cols:  []string{"role_id"},
			rows:  [][]driver.Value{{"role_reader"}},
		}, nil
	case strings.Contains(query, "FROM identity_role_grants role_grant"):
		return &samlPoolRows{
			owner: c.owner,
			cols:  []string{"feature", "data_class"},
			rows: [][]driver.Value{
				{"ask_search", "ask_reasoning"},
				{"repository_content", "source_content"},
			},
		}, nil
	default:
		c.owner.releaseRow()
		return nil, fmt.Errorf("unexpected query in samlPoolConn: %s", query)
	}
}

func (c *samlPoolConnector) releaseRow() {
	c.mu.Lock()
	c.activeRows--
	c.mu.Unlock()
}

type samlPoolRows struct {
	owner  *samlPoolConnector
	cols   []string
	rows   [][]driver.Value
	idx    int
	closed bool
}

func (r *samlPoolRows) Columns() []string { return r.cols }

func (r *samlPoolRows) Close() error {
	if !r.closed {
		r.closed = true
		r.owner.releaseRow()
	}
	return nil
}

func (r *samlPoolRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

// TestResolveSAMLExternalSubjectSingleConnectionPoolNoDeadlock is the #11863
// regression test: non-admin SAML ACS resolves subject, roles, and permission
// grants through a 1-connection pool (SetMaxOpenConns(1)). The outer
// sql.Rows from resolveActiveSAMLExternalSubject must close before nested role
// and grant queries run so at most one connection is ever held at a time.
func TestResolveSAMLExternalSubjectSingleConnectionPoolNoDeadlock(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		hasAdminRole bool
		wantQueries  int
	}{
		{name: "non_admin", hasAdminRole: false, wantQueries: 3},
		{name: "admin", hasAdminRole: true, wantQueries: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			connector := &samlPoolConnector{spec: samlPoolStubSpec{hasAdminRole: tc.hasAdminRole}}
			pool := sql.OpenDB(connector)
			pool.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = pool.Close() })

			store := NewIdentitySubjectStore(SQLDB{DB: pool})
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()

			result, err := store.ResolveSAMLExternalSubject(ctx, SAMLExternalSubjectResolutionRequest{
				ProviderConfigID:      "provider_saml",
				ExternalSubjectIDHash: "sha256:external-subject",
				GroupClaimsHash:       "sha256:groups-current",
				Now:                   time.Date(2026, 6, 22, 18, 10, 0, 0, time.UTC),
			})
			if err != nil {
				t.Fatalf("ResolveSAMLExternalSubject() on 1-conn pool error = %v", err)
			}
			if !result.Resolved || !result.KnownSubject {
				t.Fatalf("ResolveSAMLExternalSubject() = %+v, want resolved known subject", result)
			}
			if connector.maxActiveRows != 1 {
				t.Fatalf("max concurrent open rows = %d, want 1", connector.maxActiveRows)
			}
			if len(connector.queries) != tc.wantQueries {
				t.Fatalf("query count = %d, want %d", len(connector.queries), tc.wantQueries)
			}
			if tc.hasAdminRole {
				if !result.Auth.AllScopes || result.Auth.PermissionCatalogEnforced {
					t.Fatalf("admin auth = %+v, want AllScopes=true PermissionCatalogEnforced=false", result.Auth)
				}
				return
			}
			if result.Auth.AllScopes || !result.Auth.PermissionCatalogEnforced {
				t.Fatalf("non-admin auth = %+v, want AllScopes=false PermissionCatalogEnforced=true", result.Auth)
			}
			if got, want := result.Auth.RoleIDs, []string{"role_reader"}; !equalStringSlices(got, want) {
				t.Fatalf("RoleIDs = %#v, want %#v", got, want)
			}
			if got, want := result.Auth.AllowedPermissionFeatures, []string{"ask_search", "repository_content"}; !equalStringSlices(got, want) {
				t.Fatalf("AllowedPermissionFeatures = %#v, want %#v", got, want)
			}
			if got, want := result.Auth.AllowedPermissionDataClasses, []string{"ask_reasoning", "source_content"}; !equalStringSlices(got, want) {
				t.Fatalf("AllowedPermissionDataClasses = %#v, want %#v", got, want)
			}
		})
	}
}
