// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type SQLDB = pgshared.SQLDB

func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrapWith(ctx, pgshared.SQLDB{DB: database})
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

func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	_ = prefix
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin := postgresproof.DisposableAdminDSN(t, dsn)
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, applyLiveBootstrap)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

func upsertFactsForTest(ctx context.Context, database db.ExecQueryer, scopeID, generationID string, envelopes []facts.Envelope) error {
	stream := make(chan facts.Envelope, len(envelopes))
	for _, env := range envelopes {
		stream <- env
	}
	close(stream)
	_, err := factstreaming.UpsertStreamingFacts(ctx, database, stream, scopeID, generationID, nil)
	return err
}

func factschemaSchemaDir(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu-sdk/factschema")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("resolve eshu-sdk/factschema module dir: %v", err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "schema")
}

type fillLogEntry struct {
	tx    int
	query string
	args  []any
}

func fillIDs(arg any) []string {
	ids, ok := arg.(*array.StringArray)
	if !ok {
		panic(fmt.Sprintf("fill update bound %T, want *array.StringArray", arg))
	}
	return []string(*ids)
}

func lessKey(a, b [3]string) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

type fakeRows struct {
	rows  [][]any
	index int
}

func (r *fakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return fmt.Errorf("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("fake rows scan: got %d dests for %d cols", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			if v, ok := row[i].(string); ok {
				*target = v
			} else {
				return fmt.Errorf("fake rows scan col %d: %T into *string", i, row[i])
			}
		case *bool:
			if v, ok := row[i].(bool); ok {
				*target = v
			} else {
				return fmt.Errorf("fake rows scan col %d: %T into *bool", i, row[i])
			}
		case *int64:
			switch v := row[i].(type) {
			case int64:
				*target = v
			case int:
				*target = int64(v)
			default:
				return fmt.Errorf("fake rows scan col %d: %T into *int64", i, row[i])
			}
		default:
			return fmt.Errorf("fake rows scan: unsupported dest %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return fmt.Errorf("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("fake rows scan: got %d dests for %d cols", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			if v, ok := row[i].(string); ok {
				*target = v
			}
		case *bool:
			if v, ok := row[i].(bool); ok {
				*target = v
			}
		case *[]byte:
			if v, ok := row[i].([]byte); ok {
				*target = v
			}
		case *int64:
			switch v := row[i].(type) {
			case int64:
				*target = v
			case int:
				*target = int64(v)
			}
		case *time.Time:
			if v, ok := row[i].(time.Time); ok {
				*target = v
			}
		default:
			return fmt.Errorf("fake rows scan: unsupported dest %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

type fakeExecQueryer struct {
	mu                               sync.Mutex
	queries                          []fakeQueryCall
	queryResponses                   []queueFakeRows
	beginReadOnlyRepeatableReadCalls int
	transactionQueryCalls            int
	transactionCommitCalls           int
	transactionRollbackCalls         int
	beginReadOnlyRepeatableReadErr   error
	transactionCommitErr             error
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := fakeQueryCall{query: query}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			args = args[1:]
		}
	}
	call.args = args
	f.queries = append(f.queries, call)
	if len(f.queryResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	next := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if next.err != nil {
		return nil, next.err
	}
	return &next, nil
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return fakeExecResult{}, nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(_ context.Context) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeOverlayTx{parent: f}, nil
}

type fakeExecResult struct{}

func (fakeExecResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeExecResult) RowsAffected() (int64, error) { return 0, nil }

type fakeOverlayTx struct {
	parent *fakeExecQueryer
}

func (t *fakeOverlayTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	t.parent.mu.Lock()
	t.parent.transactionQueryCalls++
	t.parent.mu.Unlock()
	return t.parent.QueryContext(ctx, query, args...)
}

func (t *fakeOverlayTx) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return fakeExecResult{}, nil
}

func (t *fakeOverlayTx) Commit() error {
	t.parent.mu.Lock()
	t.parent.transactionCommitCalls++
	err := t.parent.transactionCommitErr
	t.parent.mu.Unlock()
	return err
}

func (t *fakeOverlayTx) Rollback() error {
	t.parent.mu.Lock()
	t.parent.transactionRollbackCalls++
	t.parent.mu.Unlock()
	return nil
}
