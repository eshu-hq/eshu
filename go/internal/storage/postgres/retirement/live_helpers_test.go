// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type liveSQLDB struct{ DB *sql.DB }

func (d liveSQLDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, query, args...)
}

func (d liveSQLDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.DB.QueryContext(ctx, query, args...)
}

func (d liveSQLDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return liveSQLTx{Tx: tx}, nil
}

type liveSQLTx struct{ Tx *sql.Tx }

func (t liveSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, args...)
}

func (t liveSQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t liveSQLTx) Commit() error   { return t.Tx.Commit() }
func (t liveSQLTx) Rollback() error { return t.Tx.Rollback() }

func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrapWith(ctx, liveSQLDB{DB: database})
}

func applyLiveBootstrapWith(ctx context.Context, exec db.ExecQueryer) error {
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly && currentSchema != "public" {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queryLiveBootstrapSchema(ctx context.Context, queryer db.Queryer) (string, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
	if err != nil {
		return "", fmt.Errorf("query current_schema(): %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read current_schema(): %w", err)
		}
		return "", fmt.Errorf("query current_schema(): no row returned")
	}
	var currentSchema string
	if err := rows.Scan(&currentSchema); err != nil {
		return "", fmt.Errorf("scan current_schema(): %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read current_schema(): %w", err)
	}
	return currentSchema, nil
}

type liveBootstrapTestRows struct {
	schema string
	read   bool
}

func (r *liveBootstrapTestRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *liveBootstrapTestRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("unexpected scan arity %d", len(dest))
	}
	p, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("unexpected scan dest %T", dest[0])
	}
	*p = r.schema
	return nil
}

func (r *liveBootstrapTestRows) Err() error   { return nil }
func (r *liveBootstrapTestRows) Close() error { return nil }

type liveBootstrapTestExec struct {
	schema   string
	queryErr error
	queries  []string
	executed []string
}

func (e *liveBootstrapTestExec) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	e.queries = append(e.queries, query)
	if e.queryErr != nil {
		return nil, e.queryErr
	}
	return &liveBootstrapTestRows{schema: e.schema}, nil
}

func (e *liveBootstrapTestExec) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	e.executed = append(e.executed, query)
	return nil, nil
}

func TestApplyLiveBootstrapPublicOnlySelection(t *testing.T) {
	t.Parallel()

	defs := migrations.BootstrapDefinitions()
	var baselineSQL, publicOnlySQL string
	nonPublicCount := 0
	for _, def := range defs {
		switch def.Path {
		case migrations.BaselinePath:
			baselineSQL = def.SQL
		case migrations.BaselinePublicOnlyPath:
			if !def.PublicOnly {
				t.Fatalf("expected %s to have PublicOnly=true", def.Path)
			}
			publicOnlySQL = def.SQL
		}
		if !def.PublicOnly {
			nonPublicCount++
		}
	}
	if baselineSQL == "" || publicOnlySQL == "" {
		t.Fatalf("expected both %s and %s in BootstrapDefinitions", migrations.BaselinePath, migrations.BaselinePublicOnlyPath)
	}

	t.Run("public_schema_applies_public_only_definitions", func(t *testing.T) {
		t.Parallel()
		exec := &liveBootstrapTestExec{schema: "public"}
		if err := applyLiveBootstrapWith(context.Background(), exec); err != nil {
			t.Fatalf("applyLiveBootstrapWith(public): %v", err)
		}
		if len(exec.queries) != 1 || exec.queries[0] != `SELECT current_schema()` {
			t.Fatalf("queries = %v, want [SELECT current_schema()]", exec.queries)
		}
		if len(exec.executed) != len(defs) {
			t.Fatalf("executed %d definitions, want %d (including public-only)", len(exec.executed), len(defs))
		}
		if !slices.Contains(exec.executed, baselineSQL) {
			t.Fatalf("missing %s SQL in public bootstrap", migrations.BaselinePath)
		}
		if !slices.Contains(exec.executed, publicOnlySQL) {
			t.Fatalf("missing %s SQL in public bootstrap", migrations.BaselinePublicOnlyPath)
		}
	})

	t.Run("isolated_schema_skips_public_only_definitions", func(t *testing.T) {
		t.Parallel()
		exec := &liveBootstrapTestExec{schema: "isolated_test_schema"}
		if err := applyLiveBootstrapWith(context.Background(), exec); err != nil {
			t.Fatalf("applyLiveBootstrapWith(isolated): %v", err)
		}
		if len(exec.queries) != 1 || exec.queries[0] != `SELECT current_schema()` {
			t.Fatalf("queries = %v, want [SELECT current_schema()]", exec.queries)
		}
		if len(exec.executed) != nonPublicCount {
			t.Fatalf("executed %d definitions, want %d (excluding public-only)", len(exec.executed), nonPublicCount)
		}
		if !slices.Contains(exec.executed, baselineSQL) {
			t.Fatalf("missing %s SQL in isolated bootstrap", migrations.BaselinePath)
		}
		if slices.Contains(exec.executed, publicOnlySQL) {
			t.Fatalf("unexpected %s SQL in isolated bootstrap", migrations.BaselinePublicOnlyPath)
		}
	})

	t.Run("schema_query_error_aborts_before_exec", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("schema probe failed")
		exec := &liveBootstrapTestExec{queryErr: wantErr}
		err := applyLiveBootstrapWith(context.Background(), exec)
		if !errors.Is(err, wantErr) {
			t.Fatalf("applyLiveBootstrapWith(error) = %v, want %v", err, wantErr)
		}
		if len(exec.executed) != 0 {
			t.Fatalf("executed %d statements after schema probe failure, want 0", len(exec.executed))
		}
	})
}

func openIsolatedLiveDB(t *testing.T, _ string, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return applyLiveBootstrap(ctx, database)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}
