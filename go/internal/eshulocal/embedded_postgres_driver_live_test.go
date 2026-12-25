// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal_test

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestStartEmbeddedPostgresBootstrapsThroughUpstreamV2Live starts the real
// embedded Postgres runtime and connects to the database it created.
//
// Every other test in this package injects a fake through newEmbeddedPostgres,
// which is right for testing this package's own lifecycle logic but means none
// of them exercises the library underneath. That matters now: go.mod points at
// upstream github.com/fergusstrange/embedded-postgres/v2 v2.0.1, whose
// Port(0) allocation, download cache, Storage layout, and deferred log tail
// only a real start can prove. A mocked runtime cannot tell whether that
// bootstrap works, and a failure there would surface as `eshu local` hanging
// or failing on a developer machine rather than in CI.
//
// Gated behind ESHU_EMBEDDED_POSTGRES_LIVE because it downloads a Postgres
// distribution on first run and binds a port. Skipping is the correct default;
// what this test exists for is to be runnable, and to fail loudly when the
// upstream bootstrap path breaks.
func TestStartEmbeddedPostgresBootstrapsThroughUpstreamV2Live(t *testing.T) {
	if os.Getenv("ESHU_EMBEDDED_POSTGRES_LIVE") == "" {
		t.Skip("set ESHU_EMBEDDED_POSTGRES_LIVE to start a real embedded Postgres")
	}

	root := t.TempDir()
	layout, err := eshulocal.BuildLayout(
		func(key string) string {
			if key == "ESHU_HOME" {
				return root
			}
			return ""
		},
		func() (string, error) { return root, nil },
		"linux",
		root,
	)
	if err != nil {
		t.Fatalf("BuildLayout() error = %v, want nil", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	managed, err := eshulocal.StartEmbeddedPostgres(ctx, layout)
	if err != nil {
		t.Fatalf("StartEmbeddedPostgres() error = %v, want nil", err)
	}
	t.Cleanup(func() {
		if err := managed.Close(); err != nil {
			t.Errorf("Close() error = %v, want nil", err)
		}
	})

	// Reaching here already proves the upstream health check succeeded: Start
	// does not return until it passes. This asserts the database the upstream
	// createdb path made is actually usable, which the health check alone
	// does not establish.
	db, err := sql.Open("pgx", managed.DSN)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	defer func() { _ = db.Close() }()

	var current string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&current); err != nil {
		t.Fatalf("SELECT current_database() error = %v, want nil", err)
	}
	if current != "postgres" {
		t.Fatalf("current_database() = %q, want %q", current, "postgres")
	}

	// The #4456 connection budget is only real if the running server actually
	// applies it. The unit guard checks the derived value; this checks that the
	// postmaster booted with it.
	//
	// The composition is the five roles in localPostgresPoolHolders -- reducer
	// and ingester from the supervisor, the MCP session api, plus the api and
	// bootstrap-index that `eshu vuln-scan repo` attaches. The satellite
	// eshu-mcp-server holds no pool; it reads through the session api. An
	// earlier version of this comment said "API + MCP + indexing", which was
	// the three-holder composition review repudiated: the API is not a
	// supervised child at all (#6603 review).
	//
	// Compare against the RESOLVED value, not the floor constant. The server is
	// started from ResolveLocalPostgresMaxConnections(os.Getenv), so an
	// environment that sets ESHU_POSTGRES_MAX_OPEN_CONNS boots a larger ceiling
	// and a constant here would fail for the wrong reason.
	var maxConns int
	if err := db.QueryRowContext(ctx, "SHOW max_connections").Scan(&maxConns); err != nil {
		t.Fatalf("SHOW max_connections error = %v, want nil", err)
	}
	wantConns := eshulocal.ResolveLocalPostgresMaxConnections(os.Getenv)
	if maxConns != wantConns {
		t.Fatalf("SHOW max_connections = %d, want %d (the resolved local pool budget)", maxConns, wantConns)
	}
}

// TestEmbeddedPostgresBootstrapMigrationsLive proves two release-blocking local
// quickstart invariants on a real embedded Postgres instance (#13281, #13282):
//   - Embedded Postgres boots PostgreSQL 18+ with UTF8 server_encoding even
//     when LANG, LC_ALL, and LC_CTYPE are unset in the parent environment.
//   - The full Postgres bootstrap migration chain (including PostgreSQL 18
//     migrations 515/516 on fact_records.domain_family) applies cleanly.
//   - Closing the handle terminates the postmaster and closes its TCP socket.
func TestEmbeddedPostgresBootstrapMigrationsLive(t *testing.T) {
	if os.Getenv("ESHU_EMBEDDED_POSTGRES_LIVE") == "" {
		t.Skip("set ESHU_EMBEDDED_POSTGRES_LIVE to start a real embedded Postgres")
	}

	for _, key := range []string{"LANG", "LC_ALL", "LC_CTYPE"} {
		prev, hadPrev := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("Unsetenv(%q) error = %v", key, err)
		}
		t.Cleanup(func() {
			if hadPrev {
				_ = os.Setenv(key, prev)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}

	root := t.TempDir()
	layout, err := eshulocal.BuildLayout(
		func(key string) string {
			if key == "ESHU_HOME" {
				return root
			}
			return ""
		},
		func() (string, error) { return root, nil },
		"linux",
		root,
	)
	if err != nil {
		t.Fatalf("BuildLayout() error = %v, want nil", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	managed, err := eshulocal.StartEmbeddedPostgres(ctx, layout)
	if err != nil {
		t.Fatalf("StartEmbeddedPostgres() error = %v, want nil", err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			if err := managed.Close(); err != nil {
				t.Errorf("Close() error = %v, want nil", err)
			}
		}
	})

	db, err := sql.Open("pgx", managed.DSN)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}

	var serverEncoding string
	if err := db.QueryRowContext(ctx, "SHOW server_encoding").Scan(&serverEncoding); err != nil {
		_ = db.Close()
		t.Fatalf("SHOW server_encoding error = %v, want nil", err)
	}
	if serverEncoding != "UTF8" {
		_ = db.Close()
		t.Fatalf("SHOW server_encoding = %q with unset LANG/LC_ALL/LC_CTYPE, want UTF8", serverEncoding)
	}

	var serverVersionNumRaw string
	if err := db.QueryRowContext(ctx, "SHOW server_version_num").Scan(&serverVersionNumRaw); err != nil {
		_ = db.Close()
		t.Fatalf("SHOW server_version_num error = %v, want nil", err)
	}
	serverVersionNum, err := strconv.Atoi(serverVersionNumRaw)
	if err != nil {
		_ = db.Close()
		t.Fatalf("parse server_version_num %q: %v", serverVersionNumRaw, err)
	}
	if serverVersionNum < 180000 || serverVersionNum >= 190000 {
		_ = db.Close()
		t.Fatalf("SHOW server_version_num = %d, want 18xxxx (PostgreSQL 18)", serverVersionNum)
	}

	if err := pgstorage.ApplyDefinitions(ctx, pgstorage.SQLDB{DB: db}, pgstorage.BootstrapDefinitions()); err != nil {
		_ = db.Close()
		t.Fatalf("ApplyDefinitions(BootstrapDefinitions) error = %v, want nil", err)
	}

	var domainFamilyNotNull bool
	if err := db.QueryRowContext(ctx, `
		SELECT attnotnull
		FROM pg_attribute
		WHERE attrelid = 'fact_records'::regclass
		  AND attname = 'domain_family'
		  AND NOT attisdropped
	`).Scan(&domainFamilyNotNull); err != nil {
		_ = db.Close()
		t.Fatalf("query fact_records.domain_family attnotnull error = %v, want nil", err)
	}
	if !domainFamilyNotNull {
		_ = db.Close()
		t.Fatal("fact_records.domain_family attnotnull = false, want true after migrations 515/516")
	}

	if err := db.Close(); err != nil {
		t.Fatalf("db.Close() error = %v, want nil", err)
	}

	closed = true
	if err := managed.Close(); err != nil {
		t.Fatalf("managed.Close() error = %v, want nil", err)
	}
	if eshulocal.ProcessAlive(managed.PID) {
		t.Fatalf("ProcessAlive(%d) = true after Close(), want postmaster stopped", managed.PID)
	}
	if eshulocal.SocketHealthy(managed.SocketPath) {
		t.Fatalf("SocketHealthy(%q) = true after Close(), want socket closed", managed.SocketPath)
	}
}
