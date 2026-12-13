// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/auth"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// seedStubDB is a non-nil ExecQueryer+Beginner whose count query reports a
// programmed local-identity count. Every other statement succeeds without
// doing anything, and every call is recorded.
type seedStubDB struct {
	count   int64
	queries []string
	execs   []string
	begins  int
}

type seedStubRows struct {
	count int64
	done  bool
}

func (r *seedStubRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *seedStubRows) Scan(dest ...any) error {
	if len(dest) == 2 {
		if tenantID, ok := dest[0].(*string); ok {
			*tenantID = "tenant_seed"
		}
		if policyRevisionHash, ok := dest[1].(*string); ok {
			*policyRevisionHash = "sha256:policy"
		}
		return nil
	}
	if len(dest) != 1 {
		return nil
	}
	if p, ok := dest[0].(*int64); ok {
		*p = r.count
	}
	return nil
}

func (r *seedStubRows) Err() error   { return nil }
func (r *seedStubRows) Close() error { return nil }

type seedStubResult struct{}

func (seedStubResult) LastInsertId() (int64, error) { return 0, nil }
func (seedStubResult) RowsAffected() (int64, error) { return 1, nil }

type seedStubTx struct {
	parent *seedStubDB
}

func (t *seedStubTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	t.parent.queries = append(t.parent.queries, query)
	return &seedStubRows{count: t.parent.count}, nil
}

func (t *seedStubTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	t.parent.execs = append(t.parent.execs, query)
	return seedStubResult{}, nil
}

func (t *seedStubTx) Commit() error   { return nil }
func (t *seedStubTx) Rollback() error { return nil }

var (
	_ db.ExecQueryer = (*seedStubDB)(nil)
	_ db.Beginner    = (*seedStubDB)(nil)
	_ db.Transaction = (*seedStubTx)(nil)
	_ db.Rows        = (*seedStubRows)(nil)
)

func (f *seedStubDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	return &seedStubRows{count: f.count}, nil
}

func (f *seedStubDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	return seedStubResult{}, nil
}

func (f *seedStubDB) Begin(_ context.Context) (db.Transaction, error) {
	f.begins++
	return &seedStubTx{parent: f}, nil
}

// noDEKGetenv returns a getenv with no DEK material under any mode.
func noDEKGetenv(mode, username, password string) func(string) string {
	return func(key string) string {
		switch key {
		case "ESHU_AUTH_BOOTSTRAP_MODE":
			return mode
		case coreAdminUsernameEnv:
			return username
		case coreAdminPasswordEnv:
			return password
		}
		return ""
	}
}

// TestStartupCompositionNoDEKDegraded pins the eshu#11713 startup contract at
// the layer that composes it (serveFullAPI calls auth.BuildWiring at main.go
// wiring time, then SeedCoreAdminBootstrap at seed time): sso-only and
// disabled deployments start without a DEK with skips, and generated mode
// with an existing identity also starts without sealing anything new.
func TestStartupCompositionNoDEKDegraded(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{auth.BootstrapModeSSOOnly, auth.BootstrapModeDisabled} {
		getenv := noDEKGetenv(mode, "", "")
		wiring, err := auth.BuildWiring(auth.Deps{Getenv: getenv})
		if err != nil || wiring == nil {
			t.Fatalf("mode %s: BuildWiring err = %v, want a wiring", mode, err)
		}
		if err := SeedCoreAdminBootstrap(context.Background(), &seedStubDB{}, getenv, nil, nil, nil); err != nil {
			t.Fatalf("mode %s: seed without DEK err = %v, want skip", mode, err)
		}
	}

	// Generated mode with an existing identity: no DEK needed, nothing sealed.
	getenv := noDEKGetenv(auth.BootstrapModeGenerated, "", "")
	wiring, err := auth.BuildWiring(auth.Deps{Getenv: getenv})
	if err != nil || wiring == nil {
		t.Fatalf("generated+existing: BuildWiring err = %v, want a wiring", err)
	}
	stub := &seedStubDB{count: 1}
	if err := SeedCoreAdminBootstrap(context.Background(), stub, getenv, nil, nil, nil); err != nil {
		t.Fatalf("generated+existing without DEK err = %v, want sealed_existing", err)
	}
}

// TestStartupCompositionGeneratedFreshRequiresDEK pins the one startup that
// still fails without a DEK: generated mode with no existing identity would
// seal an irretrievable credential, so the seed fails closed naming the
// data-encryption key.
func TestStartupCompositionGeneratedFreshRequiresDEK(t *testing.T) {
	t.Parallel()
	getenv := noDEKGetenv(auth.BootstrapModeGenerated, "", "")
	wiring, err := auth.BuildWiring(auth.Deps{Getenv: getenv})
	if err != nil || wiring == nil {
		t.Fatalf("BuildWiring err = %v, want a wiring (startup fails at seed, not wiring)", err)
	}
	err = SeedCoreAdminBootstrap(context.Background(), &seedStubDB{count: 0}, getenv, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "requires a configured data-encryption key") {
		t.Fatalf("generated+fresh without DEK err = %v, want requires-a-configured-data-encryption-key", err)
	}
}

// TestStartupCompositionEnvSeededNoDEK pins that an operator-supplied admin
// credential seeds without any DEK: the env path never seals a bootstrap
// envelope (the operator already holds the password).
func TestStartupCompositionEnvSeededNoDEK(t *testing.T) {
	// Keep the one-time banner out of test logs.
	previousBannerWriter := coreBootstrapBannerWriter
	coreBootstrapBannerWriter = io.Discard
	t.Cleanup(func() { coreBootstrapBannerWriter = previousBannerWriter })
	getenv := noDEKGetenv(auth.BootstrapModeGenerated, "admin", "operator-supplied-password")
	wiring, err := auth.BuildWiring(auth.Deps{Getenv: getenv})
	if err != nil || wiring == nil {
		t.Fatalf("BuildWiring err = %v, want a wiring", err)
	}
	stub := &seedStubDB{count: 0}
	if err := SeedCoreAdminBootstrap(context.Background(), stub, getenv, nil, nil, nil); err != nil {
		t.Fatalf("env-seeded without DEK err = %v, want nil", err)
	}
	if stub.begins == 0 {
		t.Fatal("env-seeded without DEK ran no transaction, want the bootstrap insert")
	}
	if !seedStubQueriesContain(stub.queries, "FROM tenants") {
		t.Fatalf("startup seed did not reconcile authorization catalog: %#v", stub.queries)
	}
}

func seedStubQueriesContain(queries []string, want string) bool {
	for _, query := range queries {
		if strings.Contains(query, want) {
			return true
		}
	}
	return false
}
