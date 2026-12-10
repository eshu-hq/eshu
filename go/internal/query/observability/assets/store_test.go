// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeAssetRows struct {
	idx        int
	items      []AssetRow
	labelsRaw  []string
	summaryRaw []string
	scanErr    error
	iterErr    error
	closed     bool
}

func (r *fakeAssetRows) Next() bool {
	if r.idx >= len(r.items) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeAssetRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) != 23 {
		return fmt.Errorf("scan dest count = %d, want 23", len(dest))
	}
	row := r.items[r.idx-1]
	*dest[0].(*string) = row.AssetID
	*dest[1].(*string) = row.AssetKind
	*dest[2].(*string) = row.Provider
	*dest[3].(*string) = row.SourceClass
	*dest[4].(*string) = row.SourceInstanceID
	*dest[5].(*string) = row.ProviderObjectUID
	*dest[6].(*string) = row.Title
	*dest[7].(*string) = row.Name
	*dest[8].(*string) = row.FolderTitle
	*dest[9].(*string) = row.ServiceName
	*dest[10].(*string) = row.Namespace
	*dest[11].(*string) = row.Environment
	*dest[12].(*string) = row.ClusterName
	*dest[13].(*string) = row.State
	*dest[14].(*string) = row.Severity
	*dest[15].(*string) = row.SanitizedURL
	if s, ok := dest[16].(interface{ Scan(any) error }); ok {
		_ = s.Scan(`{"team-a","prod"}`)
	}
	if s, ok := dest[17].(interface{ Scan(any) error }); ok {
		_ = s.Scan(`{"prom-1"}`)
	}
	if s, ok := dest[18].(interface{ Scan(any) error }); ok {
		_ = s.Scan(`{"http_requests_total"}`)
	}
	labels := `{"service":"checkout"}`
	if r.idx-1 < len(r.labelsRaw) && r.labelsRaw[r.idx-1] != "" {
		labels = r.labelsRaw[r.idx-1]
	}
	summary := `{"panel_count":4}`
	if r.idx-1 < len(r.summaryRaw) && r.summaryRaw[r.idx-1] != "" {
		summary = r.summaryRaw[r.idx-1]
	}
	*dest[19].(*string) = labels
	*dest[20].(*string) = summary
	*dest[21].(*time.Time) = row.ObservedAt
	*dest[22].(*string) = row.ScopeID
	return nil
}

func (r *fakeAssetRows) Err() error   { return r.iterErr }
func (r *fakeAssetRows) Close() error { r.closed = true; return nil }

type recordingQueryer struct {
	rows      db.Rows
	err       error
	calls     int
	lastQuery string
	lastArgs  []any
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.calls++
	q.lastQuery = query
	q.lastArgs = args
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func TestPostgresAssetStoreGuardrails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if _, err := (PostgresAssetStore{}).ListAssets(ctx, AssetFilter{Limit: 10, Grant: AssetGrant{AllScopes: true}}); !errors.Is(err, errAssetStoreUnconfigured) {
		t.Fatalf("nil reader ListAssets err = %v, want errAssetStoreUnconfigured", err)
	}
	if _, err := (PostgresAssetStore{}).LookupAssets(ctx, AssetLookup{AssetID: "a", Limit: 10, Grant: AssetGrant{AllScopes: true}}); !errors.Is(err, errAssetStoreUnconfigured) {
		t.Fatalf("nil reader LookupAssets err = %v, want errAssetStoreUnconfigured", err)
	}

	q := &recordingQueryer{}
	store := NewPostgresAssetStoreWithReadStore(q)

	// Invalid limits rejected without querying.
	for _, limit := range []int{0, -1, MaxLimit + 2} {
		if _, err := store.ListAssets(ctx, AssetFilter{Limit: limit, Grant: AssetGrant{AllScopes: true}}); !errors.Is(err, errInvalidAssetFilter) {
			t.Errorf("limit=%d err = %v, want errInvalidAssetFilter", limit, err)
		}
	}
	if _, err := store.LookupAssets(ctx, AssetLookup{AssetID: "a", Limit: GraphBindingMaxAssets + 2, Grant: AssetGrant{AllScopes: true}}); !errors.Is(err, errInvalidAssetFilter) {
		t.Errorf("lookup oversized limit err = %v, want errInvalidAssetFilter", err)
	}

	// Empty grant returns empty without querying.
	rows, err := store.ListAssets(ctx, AssetFilter{Match: AssetMatch{AssetKinds: DashboardAssetKinds}, Limit: 10})
	if err != nil || len(rows) != 0 || rows == nil {
		t.Fatalf("empty grant ListAssets = (%#v, %v), want empty non-nil slice", rows, err)
	}
	rows, err = store.LookupAssets(ctx, AssetLookup{AssetID: "a", Limit: 10})
	if err != nil || len(rows) != 0 || rows == nil {
		t.Fatalf("empty grant LookupAssets = (%#v, %v), want empty non-nil slice", rows, err)
	}

	// Empty graph-bound keys return empty without querying.
	rows, err = store.ListAssets(ctx, AssetFilter{
		Match: AssetMatch{AssetKinds: DashboardAssetKinds, HasBoundKeys: true, BoundKeys: nil},
		Grant: AssetGrant{AllScopes: true},
		Limit: 10,
	})
	if err != nil || len(rows) != 0 || rows == nil {
		t.Fatalf("empty bound keys ListAssets = (%#v, %v), want empty non-nil slice", rows, err)
	}
	if q.calls != 0 {
		t.Fatalf("queryer calls = %d, want 0", q.calls)
	}
}

func TestPostgresAssetStoreScansRowsAndUsesCacheDescribe(t *testing.T) {
	t.Parallel()

	est := time.FixedZone("EST", -5*60*60)
	observed := time.Date(2026, 12, 10, 11, 30, 0, 0, est)
	fakeRows := &fakeAssetRows{
		items: []AssetRow{{
			AssetID:           "dashboard:graf-1:d1",
			AssetKind:         AssetKindDashboard,
			Provider:          "grafana",
			SourceClass:       "observed",
			SourceInstanceID:  "graf-1",
			ProviderObjectUID: "d1",
			Title:             "Checkout Overview",
			Name:              "Checkout Overview",
			ServiceName:       "checkout",
			Namespace:         "prod",
			ObservedAt:        observed,
			ScopeID:           "scope-obs-1",
		}},
	}
	q := &recordingQueryer{rows: fakeRows}
	store := NewPostgresAssetStoreWithReadStore(q)

	got, err := store.ListAssets(context.Background(), AssetFilter{
		Match: AssetMatch{AssetKinds: DashboardAssetKinds},
		Grant: AssetGrant{AllScopes: true},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListAssets() error = %v", err)
	}
	if q.calls != 1 {
		t.Fatalf("queryer calls = %d, want 1", q.calls)
	}
	if len(q.lastArgs) == 0 || q.lastArgs[0] != pgx.QueryExecModeCacheDescribe {
		t.Fatalf("exec mode = %#v, want pgx.QueryExecModeCacheDescribe", q.lastArgs)
	}
	if !fakeRows.closed {
		t.Fatal("rows were not closed")
	}
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	row := got[0]
	if row.ObservedAt.Location() != time.UTC || !row.ObservedAt.Equal(observed) {
		t.Errorf("ObservedAt = %v (loc %v), want UTC equivalent of %v", row.ObservedAt, row.ObservedAt.Location(), observed)
	}
	if row.Labels["service"] != "checkout" {
		t.Errorf("Labels = %#v, want service=checkout", row.Labels)
	}
	if row.MetadataSummary["panel_count"] != float64(4) {
		t.Errorf("MetadataSummary = %#v, want panel_count=4", row.MetadataSummary)
	}
	if len(row.Tags) != 2 || len(row.DatasourceUIDs) != 1 || len(row.ReferencedMetrics) != 1 {
		t.Errorf("arrays = tags:%v ds:%v metrics:%v", row.Tags, row.DatasourceUIDs, row.ReferencedMetrics)
	}
}

func TestPostgresAssetStoreWrapsJSONDecodeError(t *testing.T) {
	t.Parallel()

	fakeRows := &fakeAssetRows{
		items:     []AssetRow{{AssetID: "a1", ScopeID: "s1", ObservedAt: time.Now()}},
		labelsRaw: []string{"{bad-json"},
	}
	store := NewPostgresAssetStoreWithReadStore(&recordingQueryer{rows: fakeRows})
	if _, err := store.LookupAssets(context.Background(), AssetLookup{
		AssetID: "a1", Grant: AssetGrant{AllScopes: true}, Limit: 5,
	}); err == nil {
		t.Fatal("expected JSON decode error, got nil")
	}
}
