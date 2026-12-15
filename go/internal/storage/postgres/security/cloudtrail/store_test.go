// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeRows struct {
	data [][]any
	idx  int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan arity %d != %d", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *time.Time:
			*d = row[i].(time.Time)
		case *[]byte:
			*d = row[i].([]byte)
		case *bool:
			*d = row[i].(bool)
		case *int:
			*d = row[i].(int)
		default:
			return fmt.Errorf("unsupported dest %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type spyQueryer struct {
	queries []string
	args    [][]any
	rows    [][]any
}

func (q *spyQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	return &fakeRows{data: q.rows}, nil
}

func (q *spyQueryer) QueryRowContext(_ context.Context, _ string, _ ...any) db.Row { return nil }

func TestStoreEmptyScopedGrantShortCircuitsWithZeroQueries(t *testing.T) {
	t.Parallel()

	spy := &spyQueryer{}
	store := NewStore(spy)

	page, err := store.ListActiveSummaries(context.Background(), Filter{Scoped: true})
	if err != nil {
		t.Fatalf("ListActiveSummaries() error = %v", err)
	}
	if len(page.Rows) != 0 || len(spy.queries) != 0 {
		t.Fatalf("expected zero rows and zero queries, got rows=%d queries=%d", len(page.Rows), len(spy.queries))
	}

	denied, err := store.HasLookupPermissionDenied(context.Background(), Filter{Scoped: true})
	if err != nil {
		t.Fatalf("HasLookupPermissionDenied() error = %v", err)
	}
	if denied || len(spy.queries) != 0 {
		t.Fatalf("expected denied=false and zero queries, got denied=%v queries=%d", denied, len(spy.queries))
	}
}

func TestStoreRoutesScopedAccountAndAllSQLAndEnforcesActiveGeneration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	payload := []byte(`{"account_id":"123456789012","region":"us-east-1","anchor_finding_uid":"f-1","anchor_finding_updated_at":"2026-12-15T11:00:00Z","anchor_kind":"access_key_id","anchor_value":"ASIA1","window_start":"2026-12-15T10:00:00Z","window_end":"2026-12-15T12:00:00Z","events":[],"truncated":false}`)

	t.Run("scoped query uses ActiveSummariesScopedSQL and active_generation_id", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{
			rows: [][]any{
				{"aws:123456789012:us-east-1:cloudtrail", "gen-2", "fact-1", now, payload, false},
				{"", "", "", now, []byte("{}"), true},
			},
		}
		page, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{
			Scoped:          true,
			AllowedScopeIDs: []string{"aws:123456789012:us-east-1:cloudtrail"},
			FindingUID:      "f-1",
		})
		if err != nil {
			t.Fatalf("ListActiveSummaries() error = %v", err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != ActiveSummariesScopedSQL {
			t.Fatalf("unexpected query dispatch: len=%d", len(spy.queries))
		}
		if !strings.Contains(spy.queries[0], "fr.generation_id = bs.active_generation_id") {
			t.Fatal("SQL must enforce active_generation_id")
		}
		if len(page.Rows) != 1 || !page.ScopesTruncated {
			t.Fatalf("page = %+v, want 1 row and ScopesTruncated=true", page)
		}
	})

	t.Run("account query uses ActiveSummariesByAccountSQL", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{}
		if _, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{AccountID: "123456789012"}); err != nil {
			t.Fatalf("ListActiveSummaries() error = %v", err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != ActiveSummariesByAccountSQL {
			t.Fatal("expected ActiveSummariesByAccountSQL")
		}
	})

	t.Run("permission_denied probe detects warning row", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{rows: [][]any{{1}}}
		denied, err := NewStore(spy).HasLookupPermissionDenied(context.Background(), Filter{
			Scoped:          true,
			AllowedScopeIDs: []string{"aws:123456789012:us-east-1:cloudtrail"},
		})
		if err != nil {
			t.Fatalf("HasLookupPermissionDenied() error = %v", err)
		}
		if !denied {
			t.Fatal("denied = false, want true")
		}
		if len(spy.queries) != 1 || spy.queries[0] != LookupPermissionDeniedScopedSQL {
			t.Fatal("expected LookupPermissionDeniedScopedSQL")
		}
	})
}
