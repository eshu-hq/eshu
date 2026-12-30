// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type retentionStatement struct {
	name     string
	sql      string
	required []string
}

const generationRetentionMigratedSchemaRequiredEnv = "ESHU_REQUIRE_RETENTION_MIGRATED_SCHEMA_PROOF"

func openGenerationRetentionMigratedSchema(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but neither ESHU_POSTGRES_TEST_DSN nor ESHU_POSTGRES_DSN is set", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the migrated-schema retention proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive Postgres administrative DSN: %v", err)
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		if os.Getenv(generationRetentionMigratedSchemaRequiredEnv) == "1" {
			t.Fatalf("%s=1 but ESHU_POSTGRES_DISPOSABLE is not 1: the migrated-schema proof clones a database and cannot run half-isolated", generationRetentionMigratedSchemaRequiredEnv)
		}
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the migrated-schema retention proof on a cloned database")
	}
	template := postgresproof.OpenIsolatedBootstrapTemplate(t, admin, optIn, 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, testfixtures.DB{Database: database})
		})
	_, database := postgresproof.OpenIsolatedBootstrapTemplateClone(t, admin, optIn, 5*time.Minute, template)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

func retentionSelectionPolicy(minSuperseded int, maxAge time.Duration, batchLimit int) generation.GenerationRetentionPolicy {
	return generation.GenerationRetentionPolicy{
		MinSupersededGenerations: minSuperseded,
		MaxSupersededAge:         maxAge,
		BatchGenerationLimit:     batchLimit,
		BatchRowLimit:            1_000_000_000,
		PolicyScope:              "global",
		PolicyRevision:           "7334-selection-live",
	}
}

func countScopeGenerationFacts(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) int64 {
	t.Helper()
	var facts int64
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_records WHERE scope_id = $1 AND generation_id = $2`,
		scopeID, generationID).Scan(&facts); err != nil {
		t.Fatalf("count generation facts: %v", err)
	}
	return facts
}

func remainingScopeGenerations(t *testing.T, ctx context.Context, database *sql.DB, ids []string) map[string]bool {
	t.Helper()
	remaining := make(map[string]bool, len(ids))
	rows, err := database.QueryContext(ctx, `SELECT generation_id FROM scope_generations WHERE generation_id = ANY($1::text[])`, ids)
	if err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan remaining generation: %v", err)
		}
		remaining[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query remaining generations: %v", err)
	}
	return remaining
}

func retentionSelectionScopeID(prefix string, i int) string {
	digits := "0123456789"
	return prefix + "-" + string(digits[i/10]) + string(digits[i%10])
}

func waitForMirrorLockWait(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var blocked int
		if err := database.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity
			 WHERE pid <> pg_backend_pid()
			   AND datname = current_database()
			   AND wait_event_type = 'Lock'
			   AND query LIKE '%evalplanqual-retention-mirror%'`,
		).Scan(&blocked); err != nil {
			t.Fatalf("poll mirror wait: %v", err)
		}
		if blocked > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("mirror query never blocked on the holder row lock")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func explainRetentionCustom(t *testing.T, ctx context.Context, database *sql.DB, statement string, candidates []string) []byte {
	t.Helper()
	var plan []byte
	if err := database.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) "+statement, candidates).Scan(&plan); err != nil {
		t.Fatalf("explain custom plan: %v", err)
	}
	return plan
}

func explainRetentionGeneric(t *testing.T, ctx context.Context, database *sql.DB, statement string, candidates []string) []byte {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN; SET LOCAL plan_cache_mode = force_generic_plan; PREPARE retention_probe(text[]) AS "+statement); err != nil {
		t.Fatalf("prepare generic plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE retention_probe; ROLLBACK") }()
	literal := "'{" + strings.Join(candidates, ",") + "}'::text[]"
	var plan []byte
	if err := conn.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) EXECUTE retention_probe("+literal+")").Scan(&plan); err != nil {
		t.Fatalf("explain generic plan: %v", err)
	}
	return plan
}

func retentionCountsWith(t *testing.T, ctx context.Context, database *sql.DB, statement string, candidates []string) map[string]int64 {
	t.Helper()
	tx, err := testfixtures.DB{Database: database}.Begin(ctx)
	if err != nil {
		t.Fatalf("begin count: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, statement, candidates)
	if err != nil {
		t.Fatalf("row count: %v", err)
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]int64{}
	for rows.Next() {
		var gen, table string
		var n int64
		if err := rows.Scan(&gen, &table, &n); err != nil {
			t.Fatalf("scan row count: %v", err)
		}
		counts[gen+"|"+table] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("row count: %v", err)
	}
	return counts
}

func execRetentionSeed(t *testing.T, ctx context.Context, database *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, statement, args...); err != nil {
		t.Fatalf("exec %q: %v", strings.Fields(statement)[0], err)
	}
}
