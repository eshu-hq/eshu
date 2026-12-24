// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdstore

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestCICDRunWatermarkSchemaSQL(t *testing.T) {
	t.Parallel()

	schema := CICDRunWatermarkSchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS cicd_run_watermarks",
		"scope_id TEXT NOT NULL",
		"repository TEXT NOT NULL",
		"generation_id TEXT NOT NULL",
		"fencing_token BIGINT NOT NULL",
		"last_run_id TEXT NOT NULL",
		"PRIMARY KEY (scope_id, repository)",
	} {
		if !strings.Contains(schema, want) {
			t.Fatalf("CICDRunWatermarkSchemaSQL() missing %q:\n%s", want, schema)
		}
	}
}

func TestCICDRunWatermarkStoreSaveThenLoadRoundTrips(t *testing.T) {
	t.Parallel()

	database := &cicdWatermarkTestDB{
		execResults: []sql.Result{cicdWatermarkRowsResult{rowsAffected: 1}},
		queryRows: [][]any{
			{"200", "generation-1", int64(5), time.Date(2026, 7, 24, 0, 0, 0, 0, time.UTC)},
		},
	}
	store := NewCICDRunWatermarkStore(database)
	key := WatermarkKey{ScopeID: "ci-cd:github-actions:example/repo", Repository: "example/repo"}

	if err := store.Save(context.Background(), Watermark{
		Key: key, LastRunID: "200", GenerationID: "generation-1", FencingToken: 5,
	}); err != nil {
		t.Fatalf("Save() error = %v, want nil", err)
	}

	got, ok, err := store.Load(context.Background(), key)
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if !ok {
		t.Fatalf("Load() ok = false, want true")
	}
	if got.LastRunID != "200" || got.FencingToken != 5 {
		t.Fatalf("Load() = %+v, want LastRunID=200 FencingToken=5", got)
	}
}

func TestCICDRunWatermarkStoreLoadMissReturnsNotFound(t *testing.T) {
	t.Parallel()

	database := &cicdWatermarkTestDB{}
	store := NewCICDRunWatermarkStore(database)
	_, ok, err := store.Load(context.Background(), WatermarkKey{ScopeID: "scope-1", Repository: "octo/repo"})
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if ok {
		t.Fatalf("Load() ok = true, want false for a miss")
	}
}

// TestCICDRunWatermarkStoreSaveRejectsOlderFence proves the store-level
// fencing guard: a superseded claim (0 rows affected because the SQL WHERE
// guard blocked the update) must surface ErrStaleFence, the same contract
// awscloud/checkpoint's Postgres store proves.
func TestCICDRunWatermarkStoreSaveRejectsOlderFence(t *testing.T) {
	t.Parallel()

	database := &cicdWatermarkTestDB{execResults: []sql.Result{cicdWatermarkRowsResult{rowsAffected: 0}}}
	store := NewCICDRunWatermarkStore(database)
	err := store.Save(context.Background(), Watermark{
		Key:          WatermarkKey{ScopeID: "scope-1", Repository: "octo/repo"},
		LastRunID:    "100",
		GenerationID: "generation-1",
		FencingToken: 2,
	})
	if !errors.Is(err, ErrStaleFence) {
		t.Fatalf("Save() error = %v, want ErrStaleFence", err)
	}
	if len(database.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(database.execs))
	}
	query := database.execs[0].query
	for _, want := range []string{
		"ON CONFLICT (scope_id, repository) DO UPDATE",
		"cicd_run_watermarks.generation_id = EXCLUDED.generation_id",
		"AND cicd_run_watermarks.fencing_token <= EXCLUDED.fencing_token",
		"cicd_run_watermarks.generation_id <> EXCLUDED.generation_id",
		"AND cicd_run_watermarks.last_run_id::bigint <= EXCLUDED.last_run_id::bigint",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("Save() query missing %q:\n%s", want, query)
		}
	}
}

func TestCICDRunWatermarkStoreSaveRejectsInvalidWatermark(t *testing.T) {
	t.Parallel()

	store := NewCICDRunWatermarkStore(&cicdWatermarkTestDB{})
	if err := store.Save(context.Background(), Watermark{}); err == nil {
		t.Fatalf("Save() error = nil, want validation error")
	}
}

func TestCICDRunWatermarkStoreLoadRejectsInvalidKey(t *testing.T) {
	t.Parallel()

	store := NewCICDRunWatermarkStore(&cicdWatermarkTestDB{})
	if _, ok, err := store.Load(context.Background(), WatermarkKey{}); err == nil || ok {
		t.Fatalf("Load() = (ok=%v, err=%v), want (false, validation error)", ok, err)
	}
}

func TestCICDRunWatermarkStoreLoadWrapsDriverErrors(t *testing.T) {
	t.Parallel()

	key := WatermarkKey{ScopeID: "scope-1", Repository: "octo/repo"}
	validRow := []any{"200", "generation-1", int64(5), time.Date(2026, 7, 24, 0, 0, 0, 0, time.UTC)}
	wantErr := errors.New("boom")

	for _, tc := range []struct {
		name string
		db   *cicdWatermarkTestDB
	}{
		{name: "query error", db: &cicdWatermarkTestDB{queryErr: wantErr}},
		{name: "empty rows error", db: &cicdWatermarkTestDB{rowsErr: wantErr}},
		{name: "scan error", db: &cicdWatermarkTestDB{queryRows: [][]any{validRow}, scanErr: wantErr}},
		{name: "post-scan rows error", db: &cicdWatermarkTestDB{queryRows: [][]any{validRow}, rowsErr: wantErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := NewCICDRunWatermarkStore(tc.db)
			if _, ok, err := store.Load(context.Background(), key); ok || !errors.Is(err, wantErr) {
				t.Fatalf("Load() = (ok=%v, err=%v), want (false, wrapping %v)", ok, err, wantErr)
			}
		})
	}
}

func TestWatermarkKeyAndValueValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		key  WatermarkKey
	}{
		{"missing scope_id", WatermarkKey{Repository: "octo/repo"}},
		{"missing repository", WatermarkKey{ScopeID: "scope-1"}},
		{"missing both", WatermarkKey{}},
	} {
		if err := tc.key.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", tc.name)
		}
	}
	base := Watermark{
		Key:          WatermarkKey{ScopeID: "scope-1", Repository: "octo/repo"},
		LastRunID:    "42",
		GenerationID: "generation-1",
		FencingToken: 1,
	}
	for _, tc := range []struct {
		name    string
		mutate  func(Watermark) Watermark
		wantErr bool
	}{
		{"complete", func(w Watermark) Watermark { return w }, false},
		{"missing last_run_id", func(w Watermark) Watermark { w.LastRunID = ""; return w }, true},
		{"non-decimal last_run_id", func(w Watermark) Watermark { w.LastRunID = "run-42"; return w }, true},
		{"missing generation_id", func(w Watermark) Watermark { w.GenerationID = ""; return w }, true},
		{"non-positive fencing_token", func(w Watermark) Watermark { w.FencingToken = 0; return w }, true},
		{"negative fencing_token", func(w Watermark) Watermark { w.FencingToken = -1; return w }, true},
	} {
		err := tc.mutate(base).Validate()
		if tc.wantErr && err == nil {
			t.Errorf("%s: Validate() = nil, want error", tc.name)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: Validate() = %v, want nil", tc.name, err)
		}
	}
	if err := (Watermark{
		Key:          base.Key,
		LastRunID:    "run-42",
		GenerationID: base.GenerationID,
		FencingToken: base.FencingToken,
	}).Validate(); !errors.Is(err, strconv.ErrSyntax) {
		t.Fatalf("non-decimal last_run_id Validate() error = %v, want wrapped %v", err, strconv.ErrSyntax)
	}
}

func TestCICDRunWatermarkStoreRequiresDatabase(t *testing.T) {
	t.Parallel()

	store := CICDRunWatermarkStore{}
	key := WatermarkKey{ScopeID: "scope-1", Repository: "octo/repo"}
	if _, ok, err := store.Load(context.Background(), key); err == nil || ok {
		t.Fatalf("Load() = (ok=%v, err=%v), want (false, database-required error)", ok, err)
	}
	err := store.Save(context.Background(), Watermark{
		Key: key, LastRunID: "1", GenerationID: "g", FencingToken: 1,
	})
	if err == nil {
		t.Fatalf("Save() error = nil, want database-required error")
	}
}

var _ WatermarkStore = CICDRunWatermarkStore{}

type cicdWatermarkTestDB struct {
	execs       []cicdWatermarkExec
	execResults []sql.Result
	queryRows   [][]any
	queryErr    error
	scanErr     error
	rowsErr     error
}

func (database *cicdWatermarkTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	database.execs = append(database.execs, cicdWatermarkExec{query: query, args: args})
	if len(database.execResults) == 0 {
		return cicdWatermarkRowsResult{rowsAffected: 1}, nil
	}
	result := database.execResults[0]
	database.execResults = database.execResults[1:]
	return result, nil
}

func (database *cicdWatermarkTestDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if database.queryErr != nil {
		return nil, database.queryErr
	}
	return &cicdWatermarkFakeRows{
		rows:    database.queryRows,
		scanErr: database.scanErr,
		rowsErr: database.rowsErr,
	}, nil
}

type cicdWatermarkExec struct {
	query string
	args  []any
}

type cicdWatermarkRowsResult struct{ rowsAffected int64 }

func (r cicdWatermarkRowsResult) LastInsertId() (int64, error) { return 0, nil }
func (r cicdWatermarkRowsResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// cicdWatermarkFakeRows implements the db.Rows seam over a canned row
// set for tests, mirroring the AWS checkpoint store test's fake DB shape.
type cicdWatermarkFakeRows struct {
	rows    [][]any
	idx     int
	scanErr error
	rowsErr error
}

func (r *cicdWatermarkFakeRows) Next() bool {
	return r.idx < len(r.rows)
}

func (r *cicdWatermarkFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx]
	if len(row) != len(dest) {
		return errors.New("cicdWatermarkFakeRows: column count mismatch")
	}
	for i, value := range row {
		switch typed := dest[i].(type) {
		case *string:
			*typed, _ = value.(string)
		case *int64:
			*typed, _ = value.(int64)
		case *time.Time:
			*typed, _ = value.(time.Time)
		default:
			return errors.New("cicdWatermarkFakeRows: unsupported dest type")
		}
	}
	r.idx++
	return nil
}

func (r *cicdWatermarkFakeRows) Err() error { return r.rowsErr }

func (r *cicdWatermarkFakeRows) Close() error { return nil }
