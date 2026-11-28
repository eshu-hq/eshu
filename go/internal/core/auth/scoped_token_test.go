// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failDriver is a stdlib-only database/sql driver whose every statement
// fails, so a non-nil *sql.DB handle exists without a live Postgres.
type failDriver struct{}

func (failDriver) Open(string) (driver.Conn, error) { return failConn{}, nil }

type failConn struct{}

func (failConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("fixture: no database") }
func (failConn) Close() error                        { return nil }
func (failConn) Begin() (driver.Tx, error)           { return nil, errors.New("fixture: no database") }

func init() { sql.Register("authfail", failDriver{}) }

func writeRegistry(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"tokens":[]}`), 0o600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return path
}

// TestBuildScopedTokenChainEnforcementTruthTable pins how core computes
// enforcement: an API key, a file registry, or an OIDC bearer resolver each
// turn enforcement on; none leaves it off.
func TestBuildScopedTokenChainEnforcementTruthTable(t *testing.T) {
	t.Parallel()
	registry := writeRegistry(t)
	database, err := sql.Open("authfail", "")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cases := []struct {
		name         string
		env          map[string]string
		apiKey       string
		db           *sql.DB
		wantEnforced bool
		wantResolver bool
	}{
		{name: "nothing configured", wantEnforced: false, wantResolver: false},
		{name: "api key only", apiKey: "k", wantEnforced: true, wantResolver: false},
		{
			name:         "file registry only",
			env:          map[string]string{"ESHU_SCOPED_TOKENS_FILE": registry},
			wantEnforced: true, wantResolver: true,
		},
		{
			name:         "oidc bearer only",
			env:          map[string]string{"ESHU_AUTH_RESOURCE_URI": "https://api.example.test"},
			db:           database,
			wantEnforced: true, wantResolver: true,
		},
		{
			name:         "database alone chains identity resolver without enforcing",
			db:           database,
			wantEnforced: false, wantResolver: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
				Getenv: func(key string) string { return tc.env[key] },
				DB:     tc.db,
				APIKey: tc.apiKey,
			})
			if err != nil {
				t.Fatalf("BuildScopedTokenChain err = %v, want nil", err)
			}
			if got.EnforcementConfigured != tc.wantEnforced {
				t.Errorf("EnforcementConfigured = %v, want %v", got.EnforcementConfigured, tc.wantEnforced)
			}
			if (got.Resolver != nil) != tc.wantResolver {
				t.Errorf("Resolver non-nil = %v, want %v", got.Resolver != nil, tc.wantResolver)
			}
		})
	}
}

func TestBuildScopedTokenChainNilGetenvReadsAsEmpty(t *testing.T) {
	t.Parallel()
	got, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{})
	if err != nil {
		t.Fatalf("BuildScopedTokenChain(zero deps) err = %v, want nil", err)
	}
	if got.EnforcementConfigured || got.Resolver != nil {
		t.Fatalf("zero deps = %+v, want unenforced with no resolver", got)
	}
}

func TestBuildScopedTokenChainFailsClosedOnBadConfig(t *testing.T) {
	t.Parallel()
	_, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			if key == "ESHU_SCOPED_TOKENS_FILE" {
				return filepath.Join(t.TempDir(), "missing.json")
			}
			return ""
		},
	})
	if err == nil || !strings.Contains(err.Error(), "resolve scoped token registry") {
		t.Fatalf("unreadable registry err = %v, want resolve scoped token registry", err)
	}

	_, err = BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			if key == "ESHU_AUTH_RESOURCE_URI" {
				return "https://api.example.test"
			}
			return ""
		},
	})
	if err == nil || !strings.Contains(err.Error(), "construct oidc bearer resolver") {
		t.Fatalf("oidc bearer without DB err = %v, want construct oidc bearer resolver", err)
	}
}
