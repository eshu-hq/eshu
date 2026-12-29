// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestSharedProjectionAcceptanceStoreUpsertAndLookup(t *testing.T) {
	t.Parallel()

	database := newSharedProjectionAcceptanceTestDB()
	store := NewSharedProjectionAcceptanceStore(database)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Microsecond)
	rows := []SharedProjectionAcceptance{
		{
			ScopeID:          "scope:git:repo-1",
			AcceptanceUnitID: "repository:r_payments",
			SourceRunID:      "run-001",
			GenerationID:     "gen-001",
			AcceptedAt:       now,
			UpdatedAt:        now,
		},
	}

	if err := store.Upsert(ctx, rows); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	gotGeneration, gotFound, err := store.Lookup(ctx, "scope:git:repo-1", "repository:r_payments", "run-001")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if !gotFound {
		t.Fatal("Lookup should find the inserted row")
	}
	if gotGeneration != "gen-001" {
		t.Fatalf("generation = %q, want %q", gotGeneration, "gen-001")
	}
}

func TestSharedProjectionAcceptanceStoreLookupByUnitReturnsNewest(t *testing.T) {
	t.Parallel()

	database := newSharedProjectionAcceptanceTestDB()
	store := NewSharedProjectionAcceptanceStore(database)
	ctx := context.Background()

	oldTime := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	newTime := oldTime.Add(30 * time.Minute)
	rows := []SharedProjectionAcceptance{
		{
			ScopeID:          "scope:git:repo-1",
			AcceptanceUnitID: "repository:r_payments",
			SourceRunID:      "run-001",
			GenerationID:     "gen-old",
			AcceptedAt:       oldTime,
			UpdatedAt:        oldTime,
		},
		{
			ScopeID:          "scope:git:repo-2",
			AcceptanceUnitID: "repository:r_payments",
			SourceRunID:      "run-001",
			GenerationID:     "gen-new",
			AcceptedAt:       newTime,
			UpdatedAt:        newTime,
		},
	}

	if err := store.Upsert(ctx, rows); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	gotGeneration, gotFound, err := store.LookupByAcceptanceUnit(ctx, "repository:r_payments", "run-001")
	if err != nil {
		t.Fatalf("LookupByAcceptanceUnit: %v", err)
	}
	if !gotFound {
		t.Fatal("LookupByAcceptanceUnit should find the newest row")
	}
	if gotGeneration != "gen-new" {
		t.Fatalf("generation = %q, want %q", gotGeneration, "gen-new")
	}
}

func TestSharedProjectionAcceptanceStoreLookupNotFound(t *testing.T) {
	t.Parallel()

	database := newSharedProjectionAcceptanceTestDB()
	store := NewSharedProjectionAcceptanceStore(database)

	gotGeneration, gotFound, err := store.Lookup(context.Background(), "scope:none", "unit:none", "run-none")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if gotGeneration != "" {
		t.Fatalf("generation = %q, want empty string", gotGeneration)
	}
	if gotFound {
		t.Fatal("found = true, want false")
	}
}

func TestSharedProjectionAcceptanceSchemaSQL(t *testing.T) {
	t.Parallel()

	sqlStr := SharedProjectionAcceptanceSchemaSQL()
	if !strings.Contains(sqlStr, "CREATE TABLE IF NOT EXISTS shared_projection_acceptance") {
		t.Fatal("missing shared_projection_acceptance table")
	}
	if !strings.Contains(sqlStr, "PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id)") {
		t.Fatal("missing bounded-unit primary key")
	}
	if !strings.Contains(sqlStr, "shared_projection_acceptance_scope_idx") {
		t.Fatal("missing scope index")
	}
	if !strings.Contains(sqlStr, "shared_projection_acceptance_updated_idx") {
		t.Fatal("missing updated_at index")
	}
}

type sharedProjectionAcceptanceRow struct {
	scopeID          string
	acceptanceUnitID string
	sourceRunID      string
	generationID     string
	acceptedAt       time.Time
	updatedAt        time.Time
}

type sharedProjectionAcceptanceTestDB struct {
	rows      map[string]sharedProjectionAcceptanceRow
	execCalls int
}

func newSharedProjectionAcceptanceTestDB() *sharedProjectionAcceptanceTestDB {
	return &sharedProjectionAcceptanceTestDB{
		rows: make(map[string]sharedProjectionAcceptanceRow),
	}
}

func (database *sharedProjectionAcceptanceTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	database.execCalls++

	switch {
	case strings.Contains(query, "CREATE TABLE") || strings.Contains(query, "CREATE INDEX"):
		return sharedIntentResult{}, nil

	default:
		return nil, fmt.Errorf("unexpected exec query: %s", query)
	}
}

func (database *sharedProjectionAcceptanceTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "INSERT INTO shared_projection_acceptance") {
		database.execCalls++
		const columnsPerRow = 6
		returned := &fake.Rows{}
		for offset := 0; offset+columnsPerRow <= len(args); offset += columnsPerRow {
			row := sharedProjectionAcceptanceRow{
				scopeID:          args[offset+0].(string),
				acceptanceUnitID: args[offset+1].(string),
				sourceRunID:      args[offset+2].(string),
				generationID:     args[offset+3].(string),
				acceptedAt:       args[offset+4].(time.Time),
				updatedAt:        args[offset+5].(time.Time),
			}
			database.rows[acceptanceKey(row.scopeID, row.acceptanceUnitID, row.sourceRunID)] = row
			returned.Data = append(returned.Data, []any{row.scopeID, row.acceptanceUnitID, row.sourceRunID})
		}
		return returned, nil
	}
	rows := make([]sharedProjectionAcceptanceRow, 0, len(database.rows))
	for _, row := range database.rows {
		rows = append(rows, row)
	}
	return queryAcceptanceRows(rows, query, args...)
}

func queryAcceptanceRows(rows []sharedProjectionAcceptanceRow, query string, args ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "UNNEST("):
		if len(args) != 3 {
			return nil, fmt.Errorf("expected 3 array args, got %d", len(args))
		}
		scopes, ok := args[0].([]string)
		if !ok {
			return nil, fmt.Errorf("batch arg 0 is %T, want []string", args[0])
		}
		units, ok := args[1].([]string)
		if !ok {
			return nil, fmt.Errorf("batch arg 1 is %T, want []string", args[1])
		}
		runs, ok := args[2].([]string)
		if !ok {
			return nil, fmt.Errorf("batch arg 2 is %T, want []string", args[2])
		}
		byKey := make(map[string]sharedProjectionAcceptanceRow, len(rows))
		for _, row := range rows {
			byKey[acceptanceKey(row.scopeID, row.acceptanceUnitID, row.sourceRunID)] = row
		}
		var matches [][]any
		for i := range scopes {
			if row, ok := byKey[acceptanceKey(scopes[i], units[i], runs[i])]; ok {
				matches = append(matches, []any{row.scopeID, row.acceptanceUnitID, row.sourceRunID, row.generationID})
			}
		}
		return &acceptanceRows{data: matches, idx: -1}, nil

	case strings.Contains(query, "WHERE scope_id = $1"):
		if len(args) != 3 {
			return nil, fmt.Errorf("expected 3 args, got %d", len(args))
		}
		scopeID := args[0].(string)
		acceptanceUnitID := args[1].(string)
		sourceRunID := args[2].(string)

		var matches [][]any
		for _, row := range rows {
			if row.scopeID == scopeID &&
				row.acceptanceUnitID == acceptanceUnitID &&
				row.sourceRunID == sourceRunID {
				matches = append(matches, []any{row.generationID})
			}
		}
		return &acceptanceRows{data: matches, idx: -1}, nil

	case strings.Contains(query, "WHERE acceptance_unit_id = $1"):
		if len(args) != 2 {
			return nil, fmt.Errorf("expected 2 args, got %d", len(args))
		}
		acceptanceUnitID := args[0].(string)
		sourceRunID := args[1].(string)

		var newest *sharedProjectionAcceptanceRow
		for _, row := range rows {
			if row.acceptanceUnitID != acceptanceUnitID || row.sourceRunID != sourceRunID {
				continue
			}
			if newest == nil || row.updatedAt.After(newest.updatedAt) {
				candidate := row
				newest = &candidate
			}
		}
		if newest == nil {
			return &acceptanceRows{idx: -1}, nil
		}
		return &acceptanceRows{data: [][]any{{newest.generationID}}, idx: -1}, nil

	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

type acceptanceRows struct {
	data [][]any
	idx  int
}

func (r *acceptanceRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}

func (r *acceptanceRows) Scan(dest ...any) error {
	if r.idx < 0 || r.idx >= len(r.data) {
		return fmt.Errorf("scan out of range")
	}
	row := r.data[r.idx]
	if len(dest) != len(row) {
		return fmt.Errorf("scan: got %d dest, have %d cols", len(dest), len(row))
	}
	for i, val := range row {
		switch d := dest[i].(type) {
		case *string:
			*d = val.(string)
		default:
			return fmt.Errorf("unsupported scan dest type %T", dest[i])
		}
	}
	return nil
}

func (r *acceptanceRows) Err() error   { return nil }
func (r *acceptanceRows) Close() error { return nil }

func acceptanceKey(scopeID, acceptanceUnitID, sourceRunID string) string {
	return scopeID + "|" + acceptanceUnitID + "|" + sourceRunID
}

type lookupBatchStubDB struct {
	queryCalls int
	chunkSizes []int
	rowsFn     func(query string, args ...any) (db.Rows, error)
}

func (s *lookupBatchStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return sharedIntentResult{}, nil
}

func (s *lookupBatchStubDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.queryCalls++
	if len(args) > 0 {
		if scopes, ok := args[0].([]string); ok {
			s.chunkSizes = append(s.chunkSizes, len(scopes))
		}
	}
	return s.rowsFn(query, args...)
}

type errorAcceptanceRows struct {
	hasNext bool
	scanErr error
	iterErr error
}

func (r *errorAcceptanceRows) Next() bool {
	if !r.hasNext {
		return false
	}
	r.hasNext = false
	return true
}

func (r *errorAcceptanceRows) Scan(...any) error { return r.scanErr }
func (r *errorAcceptanceRows) Err() error        { return r.iterErr }
func (r *errorAcceptanceRows) Close() error      { return nil }

func TestSharedProjectionAcceptanceStoreLookupBatch(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	stub := &lookupBatchStubDB{
		rowsFn: func(string, ...any) (db.Rows, error) {
			return nil, errors.New("should not query")
		},
	}
	store := NewSharedProjectionAcceptanceStore(stub)

	// Empty and incomplete keys must issue zero queries.
	got, err := store.LookupBatch(ctx, []sharedintent.AcceptanceKey{
		{ScopeID: " ", AcceptanceUnitID: "u", SourceRunID: "r"},
		{ScopeID: "s", AcceptanceUnitID: " ", SourceRunID: "r"},
		{ScopeID: "s", AcceptanceUnitID: "u", SourceRunID: " "},
	})
	if err != nil {
		t.Fatalf("LookupBatch(blank) error = %v", err)
	}
	if len(got) != 0 || stub.queryCalls != 0 {
		t.Fatalf("LookupBatch(blank) = (%v, %d calls), want empty / 0 calls", got, stub.queryCalls)
	}

	// Multi-chunk batch with duplicates and surrounding whitespace.
	totalDistinct := sharedProjectionAcceptanceLookupChunkSize + 3
	keys := make([]sharedintent.AcceptanceKey, 0, totalDistinct+2)
	keys = append(keys, sharedintent.AcceptanceKey{ScopeID: "", AcceptanceUnitID: "u", SourceRunID: "r"})
	for i := 0; i < totalDistinct; i++ {
		keys = append(keys, sharedintent.AcceptanceKey{
			ScopeID:          fmt.Sprintf(" scope-%d ", i),
			AcceptanceUnitID: fmt.Sprintf(" unit-%d ", i),
			SourceRunID:      fmt.Sprintf(" run-%d ", i),
		})
	}
	// Duplicate of key 0.
	keys = append(keys, sharedintent.AcceptanceKey{ScopeID: "scope-0", AcceptanceUnitID: "unit-0", SourceRunID: "run-0"})

	multi := &lookupBatchStubDB{
		rowsFn: func(_ string, args ...any) (db.Rows, error) {
			scopes := args[0].([]string)
			units := args[1].([]string)
			runs := args[2].([]string)
			data := make([][]any, len(scopes))
			for i := range scopes {
				data[i] = []any{scopes[i], units[i], runs[i], "gen-" + scopes[i]}
			}
			return &acceptanceRows{data: data, idx: -1}, nil
		},
	}
	multiStore := NewSharedProjectionAcceptanceStore(multi)
	got, err = multiStore.LookupBatch(ctx, keys)
	if err != nil {
		t.Fatalf("LookupBatch(multi) error = %v", err)
	}
	if multi.queryCalls != 2 {
		t.Fatalf("queryCalls = %d, want 2", multi.queryCalls)
	}
	if len(multi.chunkSizes) != 2 || multi.chunkSizes[0] != sharedProjectionAcceptanceLookupChunkSize || multi.chunkSizes[1] != 3 {
		t.Fatalf("chunkSizes = %v, want [%d 3]", multi.chunkSizes, sharedProjectionAcceptanceLookupChunkSize)
	}
	if len(got) != totalDistinct {
		t.Fatalf("len(got) = %d, want %d", len(got), totalDistinct)
	}
	k0 := sharedintent.AcceptanceKey{ScopeID: "scope-0", AcceptanceUnitID: "unit-0", SourceRunID: "run-0"}
	if got[k0] != "gen-scope-0" {
		t.Fatalf("got[k0] = %q, want gen-scope-0", got[k0])
	}
}

func TestSharedProjectionAcceptanceStoreLookupBatchErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	keys := []sharedintent.AcceptanceKey{{ScopeID: "s1", AcceptanceUnitID: "u1", SourceRunID: "r1"}}

	queryErr := errors.New("query failed")
	queryStore := NewSharedProjectionAcceptanceStore(&lookupBatchStubDB{
		rowsFn: func(string, ...any) (db.Rows, error) { return nil, queryErr },
	})
	if _, err := queryStore.LookupBatch(ctx, keys); !errors.Is(err, queryErr) {
		t.Fatalf("QueryContext error = %v, want wrapped %v", err, queryErr)
	}

	scanErr := errors.New("scan failed")
	scanStore := NewSharedProjectionAcceptanceStore(&lookupBatchStubDB{
		rowsFn: func(string, ...any) (db.Rows, error) {
			return &errorAcceptanceRows{hasNext: true, scanErr: scanErr}, nil
		},
	})
	if _, err := scanStore.LookupBatch(ctx, keys); !errors.Is(err, scanErr) {
		t.Fatalf("Scan error = %v, want wrapped %v", err, scanErr)
	}

	iterErr := errors.New("iter failed")
	iterStore := NewSharedProjectionAcceptanceStore(&lookupBatchStubDB{
		rowsFn: func(string, ...any) (db.Rows, error) {
			return &errorAcceptanceRows{hasNext: false, iterErr: iterErr}, nil
		},
	})
	if _, err := iterStore.LookupBatch(ctx, keys); !errors.Is(err, iterErr) {
		t.Fatalf("Rows.Err error = %v, want wrapped %v", err, iterErr)
	}
}
