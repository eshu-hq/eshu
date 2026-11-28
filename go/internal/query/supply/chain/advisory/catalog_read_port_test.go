// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type rejectingCatalogReader struct {
	query string
	err   error
}

func (r *rejectingCatalogReader) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	r.query = query
	return nil, r.err
}

func TestAdvisoryCatalogQueryOnlyReadPort(t *testing.T) {
	want := errors.New("reader unavailable")
	reader := &rejectingCatalogReader{err: want}
	store := NewPostgresCatalogStoreWithReadStore(reader)
	_, err := store.ListAdvisoryCatalog(t.Context(), CatalogFilter{Limit: 1})
	if !errors.Is(err, want) || reader.query != ListCatalogQuery {
		t.Fatalf("error %v, query %q; want reader error and catalog SQL", err, reader.query)
	}
}

// TestAdvisoryCatalogRoutesFilteredPagesToPrefilter pins the #11492 query
// routing: unfiltered pages (cursor-only included) keep ListCatalogQuery
// byte-for-byte, while any active content filter routes to
// ListCatalogFilteredQuery. The cursor alone never selects the filtered
// text because cvss_score only exists after aggregation.
func TestAdvisoryCatalogRoutesFilteredPagesToPrefilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter CatalogFilter
		want   string
	}{
		{name: "unfiltered", filter: CatalogFilter{Limit: 1}, want: ListCatalogQuery},
		{name: "cursor only", filter: CatalogFilter{Limit: 1, AfterCVSS: 9.8, AfterKey: "CVE-2024-00001"}, want: ListCatalogQuery},
		{name: "severity", filter: CatalogFilter{Limit: 1, Severity: "critical"}, want: ListCatalogFilteredQuery},
		{name: "ecosystem", filter: CatalogFilter{Limit: 1, Ecosystem: "npm"}, want: ListCatalogFilteredQuery},
		{name: "query", filter: CatalogFilter{Limit: 1, Query: "CVE-2024"}, want: ListCatalogFilteredQuery},
		{name: "kev", filter: CatalogFilter{Limit: 1, KEVOnly: true}, want: ListCatalogFilteredQuery},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reader := &rejectingCatalogReader{err: errors.New("stop after routing")}
			store := NewPostgresCatalogStoreWithReadStore(reader)
			_, _ = store.ListAdvisoryCatalog(t.Context(), tt.filter)
			if reader.query != tt.want {
				t.Fatalf("routed query text mismatch for %s: got filtered=%v, want filtered=%v",
					tt.name, reader.query == ListCatalogFilteredQuery, tt.want == ListCatalogFilteredQuery)
			}
		})
	}
}
