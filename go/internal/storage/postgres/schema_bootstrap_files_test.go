// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

// containsSQLForTest is strings.Contains over case/whitespace-normalized
// SQL: baseline dump form differs from migration-era form in type casing
// and line wrapping, which presence assertions should not pin.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
