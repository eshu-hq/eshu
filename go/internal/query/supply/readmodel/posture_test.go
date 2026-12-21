// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// postureFakeRows serves preset (severity, total, affected, kev, reachable)
// rows to loadCVEImpactSummary.
type postureFakeRows struct {
	rows [][]any
	at   int
}

func (r *postureFakeRows) Next() bool   { r.at++; return r.at <= len(r.rows) }
func (r *postureFakeRows) Err() error   { return nil }
func (r *postureFakeRows) Close() error { return nil }

func (r *postureFakeRows) Scan(dest ...any) error {
	values := r.rows[r.at-1]
	if len(dest) != len(values) {
		return fmt.Errorf("scan destinations = %d, want %d", len(dest), len(values))
	}
	for i, value := range values {
		switch target := dest[i].(type) {
		case *string:
			*target = value.(string)
		case *int:
			*target = value.(int)
		default:
			return fmt.Errorf("scan destination %d has type %T", i, dest[i])
		}
	}
	return nil
}

// postureFakeReadStore records every statement the enricher sends, so the
// retired readiness probe staying retired is observable as a statement
// count.
type postureFakeReadStore struct {
	rows    [][]any
	queries []string
}

func (s *postureFakeReadStore) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	s.queries = append(s.queries, query)
	return &postureFakeRows{rows: s.rows}, nil
}

type postureFakeRow struct{}

func (postureFakeRow) Scan(...any) error { return errors.New("no row") }

func (s *postureFakeReadStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return postureFakeRow{}
}

func (s *postureFakeReadStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, errors.New("posture fake opens no snapshot")
}

// TestLoadCVEImpactSummaryServesWithoutAReadinessProbe pins the #12921
// contract: the CVE impact posture reads the supports table directly.
// Before the retirement this loader first probed the backfill marker and
// failed closed while it was incomplete; now exactly one statement runs.
func TestLoadCVEImpactSummaryServesWithoutAReadinessProbe(t *testing.T) {
	t.Parallel()

	store := &postureFakeReadStore{rows: [][]any{
		{"critical", 2, 2, 1, 1},
		{"high", 3, 1, 0, 2},
	}}
	enricher := NewPostureEnricher(store)
	var dst CVEImpactPostureSummary
	if err := enricher.loadCVEImpactSummary(context.Background(), "repository:r1", Grant{AllScopes: true}, &dst); err != nil {
		t.Fatalf("loadCVEImpactSummary() error = %v", err)
	}
	if dst.TotalFindings != 5 || dst.AffectedFindings != 3 || dst.KEVFindings != 1 || dst.ReachableFindings != 3 {
		t.Fatalf("summary = %+v, want totals 5/3/1/3", dst)
	}
	if dst.BySeverity["critical"] != 2 || dst.BySeverity["high"] != 3 {
		t.Fatalf("BySeverity = %v, want critical=2 high=3", dst.BySeverity)
	}
	if len(store.queries) != 1 {
		t.Fatalf("queries = %d, want exactly the posture query (no readiness probe): %v", len(store.queries), store.queries)
	}
}

func TestLoadCVEImpactSummaryEmptySupportsAnswerZero(t *testing.T) {
	t.Parallel()

	store := &postureFakeReadStore{}
	enricher := NewPostureEnricher(store)
	var dst CVEImpactPostureSummary
	if err := enricher.loadCVEImpactSummary(context.Background(), "repository:r1", Grant{AllScopes: true}, &dst); err != nil {
		t.Fatalf("loadCVEImpactSummary() error = %v, want nil for an empty supports table", err)
	}
	if dst.TotalFindings != 0 || dst.BySeverity != nil {
		t.Fatalf("summary = %+v, want the zero summary", dst)
	}
	if len(store.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(store.queries))
	}
}
