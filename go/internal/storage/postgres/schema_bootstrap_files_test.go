// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

func TestApplyBootstrapExecutesDefinitionsInOrder(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	if err := ApplyBootstrap(context.Background(), exec); err != nil {
		t.Fatalf("ApplyBootstrap() error = %v, want nil", err)
	}

	got := exec.statements
	defs := BootstrapDefinitions()
	want := make([]string, 0, len(defs))
	for _, def := range defs {
		want = append(want, def.SQL)
	}
	if len(got) != len(want) {
		t.Fatalf("ApplyBootstrap() executed %d statements, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statement[%d] mismatch\n got: %q\nwant: %q", i, got[i], want[i])
		}
	}
}

func TestBootstrapSQLFilesMirrorDefinitions(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", "..", "..", ".."))
	for _, def := range BootstrapDefinitions() {
		path := filepath.Join(repoRoot, def.Path)
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%q) error = %v", path, err)
		}
		if strings.TrimSpace(string(got)) != strings.TrimSpace(def.SQL) {
			t.Fatalf("file %q does not match bootstrap definition %q", path, def.Name)
		}
	}
}

func TestValidateDefinitionsRejectsBlankValues(t *testing.T) {
	t.Parallel()

	err := ValidateDefinitions([]Definition{{Name: " ", Path: "x.sql", SQL: "SELECT 1;"}})
	if err == nil {
		t.Fatal("ValidateDefinitions() error = nil, want non-nil")
	}
}

func TestApplyDefinitionsUsesSessionLockTimeoutWhenSupported(t *testing.T) {
	t.Parallel()

	exec := &recordingLockTimeoutExecutor{}
	defs := []Definition{
		{Name: "alpha", Path: "001_alpha.sql", SQL: "CREATE TABLE IF NOT EXISTS alpha(id TEXT);"},
		{Name: "beta", Path: "002_beta.sql", SQL: "CREATE TABLE IF NOT EXISTS beta(id TEXT);"},
	}
	if err := ApplyDefinitionsWithLockTimeout(context.Background(), exec, defs, 750*time.Millisecond); err != nil {
		t.Fatalf("ApplyDefinitionsWithLockTimeout() error = %v, want nil", err)
	}
	if len(exec.statements) != len(defs) {
		t.Fatalf("statements = %d, want %d", len(exec.statements), len(defs))
	}
	for i, statement := range exec.statements {
		if statement != defs[i].SQL {
			t.Fatalf("statement %d = %q, want %q", i, statement, defs[i].SQL)
		}
		if exec.lockTimeouts[i] != 750*time.Millisecond {
			t.Fatalf("lock timeout %d = %s, want 750ms", i, exec.lockTimeouts[i])
		}
	}
}

type recordingExecutor struct {
	statements []string
}

func (e *recordingExecutor) ExecContext(_ context.Context, statement string, _ ...any) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	return result{}, nil
}

type result struct{}

func (result) LastInsertId() (int64, error) { return 0, nil }

func (result) RowsAffected() (int64, error) { return 0, nil }

type recordingLockTimeoutExecutor struct {
	statements   []string
	lockTimeouts []time.Duration
}

func (e *recordingLockTimeoutExecutor) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	panic("ApplyDefinitionsWithLockTimeout should use lock-timeout execution when available")
}

func (e *recordingLockTimeoutExecutor) execContextWithLockTimeout(
	_ context.Context,
	statement string,
	lockTimeout time.Duration,
) (sql.Result, error) {
	e.statements = append(e.statements, statement)
	e.lockTimeouts = append(e.lockTimeouts, lockTimeout)
	return result{}, nil
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	return strings.Join(BootstrapStatements(), "\n")
}

// baselineStatementsForTest returns the non-PublicOnly baseline
// statements for exec fixtures that used to stitch minimal schemas from
// individual pre-squash migration files.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

func execBaselineForTest(ctx context.Context, exec db.Executor) error {
	// Install pg_trgm in public under the shared advisory lock and widen
	// the session search_path to reach it: schema-only search_paths cannot
	// resolve gin_trgm_ops, and a baseline CREATE EXTENSION would land in
	// the first isolated schema and vanish on DROP.
	if q, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var currentSchema string
		if err := q.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err == nil && currentSchema != "" {
			_, _ = exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public")
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func baselineSeedSQLForTest() (string, error) {
	const marker = "-- Seed rows (reference/singleton census, C10 bucket 1)."
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			idx := strings.Index(def.SQL, marker)
			if idx < 0 {
				return "", fmt.Errorf("baseline %s missing seed marker %q", def.Path, marker)
			}
			return def.SQL[idx:], nil
		}
	}
	return "", fmt.Errorf("baseline definition %s not found", migrations.BaselinePath)
}

var (
	pooledBaselineMu      sync.Mutex
	pooledBaselineSchemas = map[string][]string{}
	pooledBaselineSeq     atomic.Int64
)

// acquirePooledBaselineSchema returns an exclusively held schema bootstrapped
// with the full shipped v1 baseline and migrations. Reused schemas are truncated
// and re-seeded from the baseline seed tail in ~50ms instead of re-executing
// the full 918KB baseline DDL on every sequential subtest (~4.8s each).
func acquirePooledBaselineSchema(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	var dbName string
	if err := sqlDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		t.Fatalf("query current_database: %v", err)
	}

	var schemaName string
	pooledBaselineMu.Lock()
	if free := pooledBaselineSchemas[dbName]; len(free) > 0 {
		schemaName = free[len(free)-1]
		pooledBaselineSchemas[dbName] = free[:len(free)-1]
	}
	pooledBaselineMu.Unlock()

	if schemaName == "" {
		schemaName = fmt.Sprintf("liveness_proof_pool_%d", pooledBaselineSeq.Add(1))
		if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
			t.Fatalf("create proof schema: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		if err := execBaselineForTest(ctx, sqlDB); err != nil {
			t.Fatalf("apply baseline: %v", err)
		}
	} else {
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		var truncateSQL string
		if err := sqlDB.QueryRowContext(ctx, `
SELECT COALESCE(
	'TRUNCATE TABLE ' || string_agg(format('%I.%I', n.nspname, c.relname), ', ') || ' RESTART IDENTITY CASCADE',
	''
)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
  AND c.relname <> 'eshu_schema_migrations'`, schemaName).Scan(&truncateSQL); err != nil {
			t.Fatalf("build truncate statement: %v", err)
		}
		if truncateSQL != "" {
			if _, err := sqlDB.ExecContext(ctx, truncateSQL); err != nil {
				t.Fatalf("truncate pooled proof schema: %v", err)
			}
		}
		seedSQL, err := baselineSeedSQLForTest()
		if err != nil {
			t.Fatalf("load baseline seed sql: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("re-seed pooled proof schema: %v", err)
		}
	}

	t.Cleanup(func() {
		if t.Failed() {
			_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			return
		}
		pooledBaselineMu.Lock()
		pooledBaselineSchemas[dbName] = append(pooledBaselineSchemas[dbName], schemaName)
		pooledBaselineMu.Unlock()
	})
	return schemaName
}

// containsSQLForTest is strings.Contains over case/whitespace-normalized
// SQL: baseline dump form differs from migration-era form in type casing
// and line wrapping, which presence assertions should not pin.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
