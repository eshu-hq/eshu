// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type seedCtxKey struct{}

type singleBoolRows struct {
	val  bool
	read bool
}

func (r *singleBoolRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *singleBoolRows) Scan(dest ...any) error {
	if len(dest) == 1 {
		if b, ok := dest[0].(*bool); ok {
			*b = r.val
			return nil
		}
	}
	return errors.New("unexpected scan target")
}

func (*singleBoolRows) Err() error   { return nil }
func (*singleBoolRows) Close() error { return nil }

type seedLedgerTestDB struct {
	queryCtxs []context.Context
	onQuery   func(call int)
}

func (d *seedLedgerTestDB) ExecContext(ctx context.Context, _ string, _ ...any) (sql.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, nil
}

func (d *seedLedgerTestDB) QueryContext(ctx context.Context, _ string, _ ...any) (db.Rows, error) {
	d.queryCtxs = append(d.queryCtxs, ctx)
	if d.onQuery != nil {
		d.onQuery(len(d.queryCtxs))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &singleBoolRows{val: true}, nil
}

type seedLedgerTestGraphReader struct {
	runCtxs []context.Context
	onRun   func(call int)
}

func (r *seedLedgerTestGraphReader) Run(ctx context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	r.runCtxs = append(r.runCtxs, ctx)
	if r.onRun != nil {
		r.onRun(len(r.runCtxs))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, nil
}

func (*seedLedgerTestGraphReader) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestSeedProjectedSourceLedgersPropagatesContextAndSucceeds(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), seedCtxKey{}, "caller-startup-ctx")
	database := &seedLedgerTestDB{}
	reader := &seedLedgerTestGraphReader{}

	if _, err := SeedProjectedSourceLedgers(ctx, database, reader); err != nil {
		t.Fatalf("SeedProjectedSourceLedgers() error = %v, want nil", err)
	}
	if len(reader.runCtxs) != 2 {
		t.Fatalf("graph Run calls = %d, want 2 (interproc + taint node count guards)", len(reader.runCtxs))
	}
	for i, got := range reader.runCtxs {
		if got.Value(seedCtxKey{}) != "caller-startup-ctx" {
			t.Fatalf("graph Run call %d did not receive caller ctx", i+1)
		}
	}
	if len(database.queryCtxs) == 0 {
		t.Fatal("expected projected source edge backfill state check queries, got 0")
	}
	for i, got := range database.queryCtxs {
		if got.Value(seedCtxKey{}) != "caller-startup-ctx" {
			t.Fatalf("database QueryContext call %d did not receive caller ctx", i+1)
		}
	}
}

func TestSeedProjectedSourceLedgersCancelsOnStage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		cancelBefore   int // 0 = before call, 1 = after stage 1 graph count, 2 = after stage 2 graph count
		wantErrSubstr  string
		wantGraphCalls int
		wantDBQueries  int
	}{
		{
			name:           "stage 1 interproc edge backfill",
			cancelBefore:   0,
			wantErrSubstr:  "code interproc projected edge backfill",
			wantGraphCalls: 1,
			wantDBQueries:  0,
		},
		{
			name:           "stage 2 taint node backfill",
			cancelBefore:   1,
			wantErrSubstr:  "code taint evidence projected node backfill",
			wantGraphCalls: 2,
			wantDBQueries:  0,
		},
		{
			name:           "stage 3 projected source edge backfill",
			cancelBefore:   2,
			wantErrSubstr:  "projected source edge backfill",
			wantGraphCalls: 2,
			wantDBQueries:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if tc.cancelBefore == 0 {
				cancel()
			}
			database := &seedLedgerTestDB{}
			reader := &seedLedgerTestGraphReader{
				onRun: func(call int) {
					if tc.cancelBefore == 1 && call == 2 {
						cancel()
					}
				},
			}
			if tc.cancelBefore == 2 {
				database.onQuery = func(call int) {
					if call == 1 {
						cancel()
					}
				}
			}

			_, err := SeedProjectedSourceLedgers(ctx, database, reader)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("SeedProjectedSourceLedgers() error = %v, want context.Canceled", err)
			}
			if !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("SeedProjectedSourceLedgers() error = %q, want substring %q", err.Error(), tc.wantErrSubstr)
			}
			if len(reader.runCtxs) != tc.wantGraphCalls {
				t.Fatalf("graph Run calls = %d, want %d", len(reader.runCtxs), tc.wantGraphCalls)
			}
			if len(database.queryCtxs) != tc.wantDBQueries {
				t.Fatalf("database QueryContext calls = %d, want %d", len(database.queryCtxs), tc.wantDBQueries)
			}
		})
	}
}
