// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

type fakeRows struct {
	data    [][]any
	idx     int
	scanErr error
	iterErr error
	closed  bool
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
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

func (r *fakeRows) Err() error { return r.iterErr }
func (r *fakeRows) Close() error {
	r.closed = true
	return nil
}

type spyQueryer struct {
	queries  []string
	args     [][]any
	rows     [][]any
	queryErr error
	scanErr  error
	iterErr  error
	lastRows *fakeRows
}

func (q *spyQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	r := &fakeRows{
		data:    q.rows,
		scanErr: q.scanErr,
		iterErr: q.iterErr,
	}
	q.lastRows = r
	return r, nil
}

func (q *spyQueryer) QueryRowContext(_ context.Context, _ string, _ ...any) db.Row { return nil }

func TestNewStoreAndNilReceiverGuards(t *testing.T) {
	t.Parallel()

	if NewStore(nil) != nil {
		t.Fatal("NewStore(nil) != nil, want nil")
	}

	var nilStore *Store
	if _, err := nilStore.ListActiveSummaries(context.Background(), Filter{}); err == nil {
		t.Fatal("nil Store.ListActiveSummaries() error = nil, want error")
	}
	if denied, err := nilStore.HasLookupPermissionDenied(context.Background(), Filter{}); err == nil || denied {
		t.Fatalf("nil Store.HasLookupPermissionDenied() = (%v, %v), want (false, err)", denied, err)
	}

	emptyStore := &Store{}
	if _, err := emptyStore.ListActiveSummaries(context.Background(), Filter{}); err == nil {
		t.Fatal("Store{reader:nil}.ListActiveSummaries() error = nil, want error")
	}
	if denied, err := emptyStore.HasLookupPermissionDenied(context.Background(), Filter{}); err == nil || denied {
		t.Fatalf("Store{reader:nil}.HasLookupPermissionDenied() = (%v, %v), want (false, err)", denied, err)
	}
}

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

func TestStoreListActiveSummariesDispatchArgsAndTruncation(t *testing.T) {
	t.Parallel()

	loc := time.FixedZone("EST", -5*3600)
	observed := time.Date(2026, 12, 15, 7, 0, 0, 0, loc)
	payload := []byte(`{"account_id":"123456789012","region":"us-east-1","anchor_finding_uid":"f-1","anchor_finding_updated_at":"2026-12-15T11:00:00Z","anchor_kind":"access_key_id","anchor_value":"ASIA1","window_start":"2026-12-15T10:00:00Z","window_end":"2026-12-15T12:00:00Z","events":[],"truncated":false}`)

	t.Run("scoped query verifies SQL, exact bound args, UTC time, empty payload, and ScopesTruncated", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{
			rows: [][]any{
				{"aws:123456789012:us-east-1:cloudtrail", "gen-2", "fact-1", observed, payload, false},
				{"aws:123456789012:us-east-1:cloudtrail", "gen-2", "fact-empty", observed, []byte{}, false},
				{"", "", "", observed, []byte("{}"), true},
			},
		}
		scopes := []string{"aws:123456789012:us-east-1:cloudtrail"}
		page, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{
			Scoped:          true,
			AllowedScopeIDs: scopes,
			AccountID:       " 123456789012 ",
			Region:          " us-east-1 ",
			FindingUID:      " f-1 ",
			AnchorKind:      " access_key_id ",
			AnchorValue:     " ASIA1 ",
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
		wantArgs := []any{
			array.StringArray(scopes),
			"123456789012",
			"us-east-1",
			"f-1",
			"access_key_id",
			"ASIA1",
			MaxScopes + 1,
			MaxScopes,
			MaxRowsPerScope + 1,
		}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("scoped args = %#v, want %#v", spy.args[0], wantArgs)
		}
		if len(page.Rows) != 2 || !page.ScopesTruncated || page.RowsTruncated {
			t.Fatalf("page = %+v, want 2 rows, ScopesTruncated=true, RowsTruncated=false", page)
		}
		if page.Rows[0].ObservedAt.Location() != time.UTC || page.Rows[0].Payload["anchor_finding_uid"] != "f-1" {
			t.Fatalf("row[0] = %+v, want UTC timestamp and decoded payload", page.Rows[0])
		}
		if page.Rows[1].Payload != nil {
			t.Fatalf("empty rawPayload should keep Payload=nil, got %+v", page.Rows[1].Payload)
		}
		if !spy.lastRows.closed {
			t.Fatal("expected rows.Close() to be called")
		}
	})

	t.Run("account query verifies ActiveSummariesByAccountSQL and exact bound args", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{}
		if _, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{
			AccountID:   " 123456789012 ",
			Region:      " us-west-2 ",
			FindingUID:  " f-2 ",
			AnchorKind:  " principal_arn ",
			AnchorValue: " arn:aws:iam::123456789012:role/r ",
		}); err != nil {
			t.Fatalf("ListActiveSummaries() error = %v", err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != ActiveSummariesByAccountSQL {
			t.Fatal("expected ActiveSummariesByAccountSQL")
		}
		wantArgs := []any{
			"123456789012",
			"us-west-2",
			"f-2",
			"principal_arn",
			"arn:aws:iam::123456789012:role/r",
			MaxScopes + 1,
			MaxScopes,
			MaxRowsPerScope + 1,
		}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("account args = %#v, want %#v", spy.args[0], wantArgs)
		}
	})

	t.Run("all query verifies ActiveSummariesAllSQL and exact bound args", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{}
		if _, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{
			Region:      " eu-west-1 ",
			FindingUID:  " f-3 ",
			AnchorKind:  " access_key_id ",
			AnchorValue: " ASIA3 ",
		}); err != nil {
			t.Fatalf("ListActiveSummaries() error = %v", err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != ActiveSummariesAllSQL {
			t.Fatal("expected ActiveSummariesAllSQL")
		}
		wantArgs := []any{
			"eu-west-1",
			"f-3",
			"access_key_id",
			"ASIA3",
			MaxScopes + 1,
			MaxScopes,
			MaxRowsPerScope + 1,
		}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("all args = %#v, want %#v", spy.args[0], wantArgs)
		}
	})

	t.Run("per-scope MaxRowsPerScope+1 sets RowsTruncated and caps kept rows", func(t *testing.T) {
		t.Parallel()
		rows := make([][]any, 0, MaxRowsPerScope+1)
		for i := 0; i < MaxRowsPerScope+1; i++ {
			rows = append(rows, []any{
				"aws:123456789012:us-east-1:cloudtrail",
				"gen-2",
				fmt.Sprintf("fact-%03d", i),
				observed,
				payload,
				false,
			})
		}
		spy := &spyQueryer{rows: rows}
		page, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{})
		if err != nil {
			t.Fatalf("ListActiveSummaries() error = %v", err)
		}
		if len(page.Rows) != MaxRowsPerScope || !page.RowsTruncated {
			t.Fatalf("len(Rows)=%d RowsTruncated=%v, want %d and true", len(page.Rows), page.RowsTruncated, MaxRowsPerScope)
		}

		// Exact MaxRowsPerScope rows must NOT mark RowsTruncated.
		exactSpy := &spyQueryer{rows: rows[:MaxRowsPerScope]}
		exactPage, err := NewStore(exactSpy).ListActiveSummaries(context.Background(), Filter{})
		if err != nil {
			t.Fatalf("exact ListActiveSummaries() error = %v", err)
		}
		if len(exactPage.Rows) != MaxRowsPerScope || exactPage.RowsTruncated {
			t.Fatalf("exact len(Rows)=%d RowsTruncated=%v, want %d and false", len(exactPage.Rows), exactPage.RowsTruncated, MaxRowsPerScope)
		}
	})
}

func TestStoreListActiveSummariesErrorWrapping(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	t.Run("query error wrapped with %w", func(t *testing.T) {
		t.Parallel()
		queryErr := errors.New("postgres query failed")
		spy := &spyQueryer{queryErr: queryErr}
		_, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{})
		if !errors.Is(err, queryErr) {
			t.Fatalf("error = %v, want wrapped %v", err, queryErr)
		}
	})

	t.Run("scan error wrapped with %w", func(t *testing.T) {
		t.Parallel()
		scanErr := errors.New("postgres scan failed")
		spy := &spyQueryer{
			rows:    [][]any{{"s", "g", "f", now, []byte("{}"), false}},
			scanErr: scanErr,
		}
		_, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{})
		if !errors.Is(err, scanErr) {
			t.Fatalf("error = %v, want wrapped %v", err, scanErr)
		}
	})

	t.Run("fact payload decode error wrapped with %w and names fact_id", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{
			rows: [][]any{{"s", "g", "fact-broken", now, []byte("{bad-json"), false}},
		}
		_, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{})
		if !errors.Is(err, payloadstore.ErrInvalidFactPayload) || !strings.Contains(err.Error(), "fact-broken") {
			t.Fatalf("error = %v, want wrapped ErrInvalidFactPayload naming fact-broken", err)
		}
	})

	t.Run("rows.Err error wrapped with %w", func(t *testing.T) {
		t.Parallel()
		iterErr := errors.New("postgres iteration failed")
		spy := &spyQueryer{iterErr: iterErr}
		_, err := NewStore(spy).ListActiveSummaries(context.Background(), Filter{})
		if !errors.Is(err, iterErr) {
			t.Fatalf("error = %v, want wrapped %v", err, iterErr)
		}
	})
}

func TestStoreHasLookupPermissionDeniedDispatchAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("scoped probe detects warning row with exact args", func(t *testing.T) {
		t.Parallel()
		scopes := []string{"aws:123456789012:us-east-1:cloudtrail"}
		spy := &spyQueryer{rows: [][]any{{1}}}
		denied, err := NewStore(spy).HasLookupPermissionDenied(context.Background(), Filter{
			Scoped:          true,
			AllowedScopeIDs: scopes,
			AccountID:       " 123456789012 ",
			Region:          " us-east-1 ",
		})
		if err != nil || !denied {
			t.Fatalf("HasLookupPermissionDenied() = (%v, %v), want (true, nil)", denied, err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != LookupPermissionDeniedScopedSQL {
			t.Fatal("expected LookupPermissionDeniedScopedSQL")
		}
		wantArgs := []any{array.StringArray(scopes), "123456789012", "us-east-1", MaxScopes}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("scoped probe args = %#v, want %#v", spy.args[0], wantArgs)
		}
		if !spy.lastRows.closed {
			t.Fatal("expected rows.Close() to be called")
		}
	})

	t.Run("account probe uses LookupPermissionDeniedByAccountSQL and returns false when absent", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{}
		denied, err := NewStore(spy).HasLookupPermissionDenied(context.Background(), Filter{
			AccountID: " 123456789012 ",
			Region:    " us-west-2 ",
		})
		if err != nil || denied {
			t.Fatalf("HasLookupPermissionDenied() = (%v, %v), want (false, nil)", denied, err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != LookupPermissionDeniedByAccountSQL {
			t.Fatal("expected LookupPermissionDeniedByAccountSQL")
		}
		wantArgs := []any{"123456789012", "us-west-2", MaxScopes}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("account probe args = %#v, want %#v", spy.args[0], wantArgs)
		}
	})

	t.Run("all probe uses LookupPermissionDeniedAllSQL and returns false when absent", func(t *testing.T) {
		t.Parallel()
		spy := &spyQueryer{}
		denied, err := NewStore(spy).HasLookupPermissionDenied(context.Background(), Filter{
			Region: " eu-west-1 ",
		})
		if err != nil || denied {
			t.Fatalf("HasLookupPermissionDenied() = (%v, %v), want (false, nil)", denied, err)
		}
		if len(spy.queries) != 1 || spy.queries[0] != LookupPermissionDeniedAllSQL {
			t.Fatal("expected LookupPermissionDeniedAllSQL")
		}
		wantArgs := []any{"eu-west-1", MaxScopes}
		if !reflect.DeepEqual(spy.args[0], wantArgs) {
			t.Fatalf("all probe args = %#v, want %#v", spy.args[0], wantArgs)
		}
	})

	t.Run("query, scan, and rows.Err errors return false and wrap cause with %w", func(t *testing.T) {
		t.Parallel()
		queryErr := errors.New("probe query error")
		denied, err := NewStore(&spyQueryer{queryErr: queryErr}).HasLookupPermissionDenied(context.Background(), Filter{})
		if denied || !errors.Is(err, queryErr) {
			t.Fatalf("query error = (%v, %v), want (false, wrapped %v)", denied, err, queryErr)
		}

		scanErr := errors.New("probe scan error")
		denied, err = NewStore(&spyQueryer{rows: [][]any{{1}}, scanErr: scanErr}).HasLookupPermissionDenied(context.Background(), Filter{})
		if denied || !errors.Is(err, scanErr) {
			t.Fatalf("scan error = (%v, %v), want (false, wrapped %v)", denied, err, scanErr)
		}

		iterErr := errors.New("probe iter error")
		denied, err = NewStore(&spyQueryer{iterErr: iterErr}).HasLookupPermissionDenied(context.Background(), Filter{})
		if denied || !errors.Is(err, iterErr) {
			t.Fatalf("iter error = (%v, %v), want (false, wrapped %v)", denied, err, iterErr)
		}
	})
}
