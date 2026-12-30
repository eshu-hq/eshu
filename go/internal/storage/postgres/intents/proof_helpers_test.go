// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// proof_helpers_test.go holds copies of root postgres test-harness helpers
// the relocated proofs in this package share; originals stay in root.

func activeOCIWarningIndexSchemaDSN(t *testing.T, dsn string, schema string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse warning-index proof DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func baselineIndexDefinitionForTest(t *testing.T, indexName string) postgres.Definition {
	t.Helper()
	for _, def := range postgres.BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		for _, head := range []string{
			"CREATE INDEX IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX IF NOT EXISTS " + indexName,
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
		} {
			start := strings.Index(def.SQL, head)
			if start < 0 {
				continue
			}
			end := strings.Index(def.SQL[start:], ";\n")
			if end < 0 {
				t.Fatalf("baseline index statement for %s is unterminated", indexName)
			}
			stmt := def.SQL[start : start+end+1]
			// pg_dump emits plain CREATE INDEX; the retired migration
			// definitions built concurrently, and the tracked applier's
			// invalid-index cleanup keys on the CONCURRENTLY form.
			stmt = strings.Replace(stmt, "CREATE UNIQUE INDEX IF NOT EXISTS",
				"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			stmt = strings.Replace(stmt, "CREATE INDEX IF NOT EXISTS",
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			return postgres.Definition{
				Name: indexName,
				Path: "test/" + indexName + ".sql",
				SQL:  stmt + "\n",
			}
		}
	}
	t.Fatalf("001 baseline has no CREATE INDEX for %s", indexName)
	return postgres.Definition{}
}

func openAcceptanceMonotonicFixture(t *testing.T) acceptanceMonotonicFixture {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		// The reducer contention gate sets the require flag so a renamed DSN
		// variable fails the lane instead of skipping these proofs there.
		if os.Getenv(acceptanceMonotonicRequiredEnv) == "1" {
			t.Fatalf("%s=1 but neither ESHU_POSTGRES_TEST_DSN nor ESHU_POSTGRES_DSN is set", acceptanceMonotonicRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the #6679 acceptance monotonic proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	schema := fmt.Sprintf("eshu_6679_acceptance_%d", time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	// Pin pg_trgm to public before creating the schema (#9572): the
	// bootstrap's unqualified CREATE EXTENSION would otherwise install the
	// opclass into this private schema, hiding it from sibling schemas on
	// the same shared proof database. The advisory-locked shared install
	// serializes concurrent bootstraps on one database.
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE"); err != nil {
			t.Errorf("drop proof schema: %v", err)
		}
	})

	database, err := sql.Open("pgx", activeOCIWarningIndexSchemaDSN(t, dsn, schema))
	if err != nil {
		t.Fatalf("open proof database: %v", err)
	}
	database.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = database.Close() })
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}

	fixture := acceptanceMonotonicFixture{
		db:      database,
		scopeID: "scope-6679",
		genOld:  "gen-6679-old",
		genNew:  "gen-6679-new",
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	mustExecAcceptanceFixture(t, database, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind,
   partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`,
		fixture.scopeID, now)
	for generationID, observedAt := range map[string]time.Time{
		fixture.genOld: now.Add(-time.Hour),
		fixture.genNew: now,
	} {
		mustExecAcceptanceFixture(t, database, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'manual', $3, $3, 'pending')`,
			generationID, fixture.scopeID, observedAt)
	}
	return fixture
}

func openActiveOCIWarningIndexProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open warning-index proof database: %v", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping warning-index proof database: %v", err)
	}
	return db
}

func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

type acceptanceMonotonicFixture struct {
	db      *sql.DB
	scopeID string
	genOld  string
	genNew  string
}

const acceptanceMonotonicRequiredEnv = "ESHU_REQUIRE_ACCEPTANCE_MONOTONIC_PROOF"

func mustExecAcceptanceFixture(t *testing.T, database *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("exec fixture SQL: %v", err)
	}
}
