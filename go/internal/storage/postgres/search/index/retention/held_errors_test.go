// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubQueryer struct {
	rows db.Rows
	err  error
}

func (q stubQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, q.err
}

type stubRows struct {
	hasNext bool
	scanErr error
	rowsErr error
}

func (r *stubRows) Next() bool {
	if !r.hasNext {
		return false
	}
	r.hasNext = false
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	for _, d := range dest {
		if b, ok := d.(*bool); ok {
			*b = true
		}
	}
	return nil
}

func (r *stubRows) Err() error   { return r.rowsErr }
func (r *stubRows) Close() error { return nil }

// TestLockGenerationRowErrors pins every error branch of lockGenerationRow:
// every failure returns held=false and preserves the wrapped underlying cause
// so callers can classify transient errors downstream.
func TestLockGenerationRowErrors(t *testing.T) {
	sentinel := errors.New("boom-gen-lock")
	cases := []struct {
		name         string
		queryer      stubQueryer
		wantSentinel bool
	}{
		{
			name:         "query error",
			queryer:      stubQueryer{err: sentinel},
			wantSentinel: true,
		},
		{
			name:         "empty rows with rows.Err",
			queryer:      stubQueryer{rows: &stubRows{hasNext: false, rowsErr: sentinel}},
			wantSentinel: true,
		},
		{
			name:         "empty rows with nil rows.Err",
			queryer:      stubQueryer{rows: &stubRows{hasNext: false}},
			wantSentinel: false,
		},
		{
			name:         "scan error",
			queryer:      stubQueryer{rows: &stubRows{hasNext: true, scanErr: sentinel}},
			wantSentinel: true,
		},
		{
			name:         "post-scan rows.Err",
			queryer:      stubQueryer{rows: &stubRows{hasNext: true, rowsErr: sentinel}},
			wantSentinel: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			held, err := lockGenerationRow(context.Background(), tc.queryer, "gen-1")
			if held {
				t.Fatalf("lockGenerationRow() held = true on error, want false")
			}
			if err == nil {
				t.Fatalf("lockGenerationRow() err = nil, want error")
			}
			if tc.wantSentinel && !errors.Is(err, sentinel) {
				t.Fatalf("lockGenerationRow() err = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

// TestDrainWrapsGenerationLockAndHeldProbeErrors pins %w error wrapping on
// runBatch's generation-lock and held-probe non-yield failure paths.
func TestDrainWrapsGenerationLockAndHeldProbeErrors(t *testing.T) {
	sentinel := errors.New("boom-drain")
	t.Run("generation lock error", func(t *testing.T) {
		base := scriptByTable(nil, nil)
		database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
			if isGenerationLock(query) {
				return nil, sentinel
			}
			return base(query, args)
		}}
		_, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
		if !errors.Is(err, sentinel) {
			t.Fatalf("Drain() err = %v, want wrapped %v", err, sentinel)
		}
	})
	t.Run("held probe error", func(t *testing.T) {
		base := scriptByTable([][][]any{page(true, 0, 0, "", "")}, nil)
		database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
			if isHeldProbe(query) {
				return nil, sentinel
			}
			return base(query, args)
		}}
		_, err := Drain(context.Background(), database, testGeneration, &Budget{RowCap: 1 << 40})
		if !errors.Is(err, sentinel) {
			t.Fatalf("Drain() err = %v, want wrapped %v", err, sentinel)
		}
	})
}

// TestSweepSupersededWrapsGenerationLockAndHeldProbeErrors pins %w error
// wrapping on sweepStats's generation-lock and held-probe non-yield failures.
func TestSweepSupersededWrapsGenerationLockAndHeldProbeErrors(t *testing.T) {
	sentinel := errors.New("boom-sweep")
	old := Generation{ScopeID: "scope-a", GenerationID: "gen-old"}
	t.Run("generation lock error", func(t *testing.T) {
		terms := [][][]any{page(true, 0, 0, "", "")}
		documents := [][][]any{page(true, 0, 0, "", "")}
		base := supersededSweepScript([]Generation{old}, terms, documents, nil)
		genLocks := 0
		database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
			if isGenerationLock(query) {
				genLocks++
				if genLocks == 3 {
					return nil, sentinel
				}
			}
			return base(query, args)
		}}
		_, err := SweepSuperseded(context.Background(), database, time.Time{}, 0, nil)
		if !errors.Is(err, sentinel) {
			t.Fatalf("SweepSuperseded() err = %v, want wrapped %v", err, sentinel)
		}
	})
	t.Run("held probe error", func(t *testing.T) {
		terms := [][][]any{page(true, 0, 0, "", "")}
		documents := [][][]any{page(true, 0, 0, "", "")}
		stats := [][][]any{{{true, int64(0)}}}
		base := supersededSweepScript([]Generation{old}, terms, documents, stats)
		database := &scriptedDB{answer: func(query string, args []any) ([][]any, error) {
			if isHeldProbe(query) && strings.Contains(query, StatsTable) {
				return nil, sentinel
			}
			return base(query, args)
		}}
		_, err := SweepSuperseded(context.Background(), database, time.Time{}, 0, nil)
		if !errors.Is(err, sentinel) {
			t.Fatalf("SweepSuperseded() err = %v, want wrapped %v", err, sentinel)
		}
	})
}
