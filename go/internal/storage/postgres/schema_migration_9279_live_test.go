// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// Wave 2A: the deferred-004 checksum-alias dances (#9279, pre-#8028 alias)
// are retired with checksum_alias.go. What remains pinned here is the
// deferred 001 baseline receipt contract: the current deferred pin is
// accepted by equality, and an unrecognized recorded deferred checksum
// still fails loud.

const migration001DeferredUnknownChecksum = "2222222222222222222222222222222222222222222222222222222222222222"

// deferredDefinitionByName returns the current
// BootstrapDefinitionsWithoutContentSearchIndexes() entry for name, or fails
// the test -- used to compute the real deferred checksum a test must restore
// after deliberately planting a different one in the ledger.
func deferredDefinitionByName(t *testing.T, name string) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == name {
			return def
		}
	}
	t.Fatalf("no BootstrapDefinitionsWithoutContentSearchIndexes() entry for name %q", name)
	return Definition{}
}

// plantDeferredChecksumAndRestore overwrites the deferred variant's recorded
// checksum for path and registers a t.Cleanup that restores it to the real,
// current deferred checksum.
func plantDeferredChecksumAndRestore(t *testing.T, ctx context.Context, db *sql.DB, path, checksum string) {
	t.Helper()
	real := migrationChecksum(deferredDefinitionByName(t, "baseline").SQL)
	res, err := db.ExecContext(ctx,
		"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'deferred'",
		checksum, path,
	)
	if err != nil {
		t.Fatalf("plant deferred checksum for %s: %v", path, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("plant deferred checksum for %s: updated %d rows, want 1 (is the database deferred-bootstrapped?)", path, n)
	}
	t.Cleanup(func() {
		res, err := db.ExecContext(context.Background(),
			"UPDATE eshu_schema_migrations SET checksum_sha256 = $1 WHERE path = $2 AND variant = 'deferred'",
			real, path,
		)
		if err != nil {
			t.Errorf("restore deferred checksum for %s: %v", path, err)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Errorf("restore deferred checksum for %s: updated %d rows, want 1", path, n)
		}
	})
}

// open9279LiveDB opens the disposable PostgreSQL database these tests prove
// against. It must be empty of Eshu state on first use; every test
// bootstraps what it needs through the production deferred path.
func open9279LiveDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestBootstrapAcceptsCurrentDeferredChecksum001Live is the control:
// installs whose deferred 001 receipt carries the current deferred pin
// keep passing through the plain equality branch.
func TestBootstrapAcceptsCurrentDeferredChecksum001Live(t *testing.T) {
	db := open9279LiveDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("initial deferred apply bootstrap: %v", err)
	}
	current := migrationChecksum(migrations.DeferredBaselineSQL())
	plantDeferredChecksumAndRestore(t, ctx, db, migrations.BaselinePath, current)

	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrapWithoutContentSearchIndexes() with ledger recording current deferred 001 = %v, want success", err)
	}
}

// TestBootstrapRejectsUnknownDeferredChecksum001Live proves there is no
// blanket bypass: an unrecognized recorded deferred checksum for 001
// still fails loud.
func TestBootstrapRejectsUnknownDeferredChecksum001Live(t *testing.T) {
	db := open9279LiveDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("initial deferred apply bootstrap: %v", err)
	}
	plantDeferredChecksumAndRestore(t, ctx, db, migrations.BaselinePath, migration001DeferredUnknownChecksum)

	err := ApplyBootstrapWithoutContentSearchIndexes(ctx, SQLDB{DB: db})
	if err == nil || !strings.Contains(err.Error(), "checksum changed") || !strings.Contains(err.Error(), "(deferred)") {
		t.Fatalf("ApplyBootstrapWithoutContentSearchIndexes() error = %v, want deferred checksum changed for an unrecognized 001 checksum", err)
	}
}
