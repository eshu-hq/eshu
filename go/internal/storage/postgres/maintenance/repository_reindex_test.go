// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenancestore_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
)

func TestRepositoryReindexStoreRequestSortsAndDeduplicatesScopes(t *testing.T) {
	t.Parallel()

	stored := time.Date(2026, 10, 7, 12, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{
			{"git-repository-scope:a", stored},
			{"git-repository-scope:b", stored},
		}}},
	}
	store := maintenancestore.NewRepositoryReindexStore(database)

	got, err := store.RequestRepositoryReindex(context.Background(), []string{
		"git-repository-scope:b", "git-repository-scope:a", "git-repository-scope:b",
	})
	if err != nil {
		t.Fatalf("RequestRepositoryReindex() error = %v, want nil", err)
	}
	if gotLen, want := len(database.Queries), 1; gotLen != want {
		t.Fatalf("query count = %d, want %d (one statement per request)", gotLen, want)
	}
	args := database.Queries[0].Args
	if gotLen, want := len(args), 1; gotLen != want {
		t.Fatalf("query args = %d, want %d (the timestamp must come from the database clock)", gotLen, want)
	}
	if want := []string{"git-repository-scope:a", "git-repository-scope:b"}; !reflect.DeepEqual(args[0], want) {
		t.Fatalf("bound scope ids = %#v, want sorted and deduplicated %#v", args[0], want)
	}
	if gotLen, want := len(got), 2; gotLen != want {
		t.Fatalf("returned records = %d, want %d", gotLen, want)
	}
	for _, record := range got {
		if !record.RequestedAt.Equal(stored) || record.RequestedAt.Location() != time.UTC {
			t.Fatalf("record %q RequestedAt = %v, want %v in UTC", record.ScopeID, record.RequestedAt, stored.UTC())
		}
	}
	if got[0].ScopeID != "git-repository-scope:a" || got[1].ScopeID != "git-repository-scope:b" {
		t.Fatalf("records = %+v, want ordered by scope id", got)
	}
}

func TestRepositoryReindexStoreRequestQueryIsMonotonicSortedAndDistinct(t *testing.T) {
	t.Parallel()

	query := maintenancestore.RequestRepositoryReindexQuery
	for _, want := range []string{
		"INSERT INTO repository_reindex_requests",
		"SELECT DISTINCT unnest($1::text[])",
		"ORDER BY 1",
		"now()",
		"ON CONFLICT (scope_id) DO UPDATE",
		"GREATEST(",
		"RETURNING scope_id, requested_at",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("request query missing %q: %s", want, query)
		}
	}
}

func TestRepositoryReindexStoreRequestRejectsEmptyAndBlankScopes(t *testing.T) {
	t.Parallel()

	for name, scopeIDs := range map[string][]string{
		"empty": nil,
		"blank": {"git-repository-scope:a", "  "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := &fake.ExecQueryer{}
			store := maintenancestore.NewRepositoryReindexStore(database)
			if _, err := store.RequestRepositoryReindex(context.Background(), scopeIDs); err == nil {
				t.Fatal("RequestRepositoryReindex() error = nil, want non-nil")
			}
			if got := len(database.Queries); got != 0 {
				t.Fatalf("query count = %d, want 0 (nothing may be written)", got)
			}
		})
	}
}

func TestRepositoryReindexStoreRequestErrorsWhenRowsMissing(t *testing.T) {
	t.Parallel()

	stored := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{"git-repository-scope:a", stored}}}},
	}
	store := maintenancestore.NewRepositoryReindexStore(database)

	_, err := store.RequestRepositoryReindex(context.Background(), []string{"git-repository-scope:a", "git-repository-scope:b"})
	if err == nil {
		t.Fatal("RequestRepositoryReindex() error = nil, want non-nil when RETURNING yields fewer rows than requested")
	}
}

func TestRepositoryReindexStoreWatermarksReadsRowsNewerThanFleet(t *testing.T) {
	t.Parallel()

	stored := time.Date(2026, 10, 7, 12, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{"git-repository-scope:a", stored}}}},
	}
	store := maintenancestore.NewRepositoryReindexStore(database)
	after := time.Date(2026, 10, 1, 0, 0, 0, 0, time.FixedZone("PDT", -7*3600))

	got, err := store.RepositoryReindexWatermarks(context.Background(), after)
	if err != nil {
		t.Fatalf("RepositoryReindexWatermarks() error = %v, want nil", err)
	}
	if want := map[string]time.Time{"git-repository-scope:a": stored.UTC()}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watermarks = %v, want %v", got, want)
	}
	if location := got["git-repository-scope:a"].Location(); location != time.UTC {
		t.Fatalf("watermark location = %v, want UTC", location)
	}
	query := database.Queries[0]
	if !strings.Contains(query.Query, "WHERE requested_at > $1") {
		t.Fatalf("watermark query missing fleet filter: %s", query.Query)
	}
	if bound, ok := query.Args[0].(time.Time); !ok || !bound.Equal(after) || bound.Location() != time.UTC {
		t.Fatalf("bound after = %#v, want %v in UTC", query.Args[0], after.UTC())
	}
}

func TestRepositoryReindexStoreRequiresDatabase(t *testing.T) {
	t.Parallel()

	store := maintenancestore.NewRepositoryReindexStore(nil)
	if _, err := store.RequestRepositoryReindex(context.Background(), []string{"git-repository-scope:a"}); err == nil {
		t.Fatal("RequestRepositoryReindex() error = nil, want non-nil without a database")
	}
	if _, err := store.RepositoryReindexWatermarks(context.Background(), time.Time{}); err == nil {
		t.Fatal("RepositoryReindexWatermarks() error = nil, want non-nil without a database")
	}
	if _, err := store.RepositoryReindexRequestedAt(context.Background(), []string{"git-repository-scope:a"}); err == nil {
		t.Fatal("RepositoryReindexRequestedAt() error = nil, want non-nil without a database")
	}
}

func TestRepositoryReindexSchemaMatchesEmbeddedMigration(t *testing.T) {
	t.Parallel()

	// Wave 2A: the v1 baseline carries the table in pg_dump form (primary
	// key as a separate guarded constraint); pin the store DDL's shape
	// fragment-wise instead of byte-wise.
	baseline := baselineSQLForTest()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS repository_reindex_requests",
		"scope_id text NOT NULL",
		"requested_at timestamp with time zone NOT NULL",
		"repository_reindex_requests_pkey PRIMARY KEY (scope_id)",
	} {
		if !strings.Contains(baseline, want) {
			t.Fatalf("baseline missing reindex DDL fragment %q", want)
		}
	}
	_ = maintenancestore.RepositoryReindexSchemaSQL
}

// TestRequestRepositoryReindexQueryMatchesRefinalize pins the refinalize
// delta-active reindex request (#7797) to this store's upsert, so the two
// writers of repository_reindex_requests keep one stamping, monotonicity, and
// lock-order semantics.
func TestRequestRepositoryReindexQueryMatchesRefinalize(t *testing.T) {
	t.Parallel()

	if reset.RequestReindexQuery != maintenancestore.RequestRepositoryReindexQuery {
		t.Fatalf("refinalize reindex upsert drifted from the admin reindex upsert:\nrefinalize:%s\nadmin:%s",
			reset.RequestReindexQuery, maintenancestore.RequestRepositoryReindexQuery)
	}
}

// TestRepositoryReindexStoreRequestedAtReadsNamedScopes pins the #7620
// progress read: one statement returns the stored watermark of every named
// scope in UTC, keyed by scope ID, with the input trimmed, sorted, and
// deduplicated before it is bound.
func TestRepositoryReindexStoreRequestedAtReadsNamedScopes(t *testing.T) {
	t.Parallel()

	stored := time.Date(2026, 10, 7, 12, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{
			{"git-repository-scope:a", stored},
			{"git-repository-scope:b", stored},
		}}},
	}
	store := maintenancestore.NewRepositoryReindexStore(database)

	got, err := store.RepositoryReindexRequestedAt(context.Background(), []string{
		"git-repository-scope:b", " git-repository-scope:a ", "git-repository-scope:b",
	})
	if err != nil {
		t.Fatalf("RepositoryReindexRequestedAt() error = %v, want nil", err)
	}
	want := map[string]time.Time{
		"git-repository-scope:a": stored.UTC(),
		"git-repository-scope:b": stored.UTC(),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("watermarks = %v, want %v", got, want)
	}
	for scopeID, requestedAt := range got {
		if requestedAt.Location() != time.UTC {
			t.Fatalf("watermark %q location = %v, want UTC", scopeID, requestedAt.Location())
		}
	}
	if gotLen, wantLen := len(database.Queries), 1; gotLen != wantLen {
		t.Fatalf("query count = %d, want %d (one statement per read)", gotLen, wantLen)
	}
	query := database.Queries[0]
	if args, ok := query.Args[0].([]string); !ok || !reflect.DeepEqual(args, []string{"git-repository-scope:a", "git-repository-scope:b"}) {
		t.Fatalf("bound scope ids = %#v, want trimmed, sorted, and deduplicated", query.Args[0])
	}
}

// TestRepositoryReindexStoreRequestedAtQueryIsScopedPointRead pins the
// progress read's shape: a point read on the primary key for exactly the
// named scopes, never a fleet-filtered scan.
func TestRepositoryReindexStoreRequestedAtQueryIsScopedPointRead(t *testing.T) {
	t.Parallel()

	query := maintenancestore.RepositoryReindexRequestedAtQuery
	for _, want := range []string{
		"FROM repository_reindex_requests",
		"scope_id = ANY($1",
		"requested_at",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("requested-at query missing %q: %s", want, query)
		}
	}
	if strings.Contains(query, "requested_at >") {
		t.Fatalf("requested-at query must not carry the fleet filter; it reads the exact rows compared:\n%s", query)
	}
}

// TestRepositoryReindexStoreRequestedAtRejectsEmptyAndBlankScopes pins that
// the progress read rejects an empty or blank scope list before querying.
func TestRepositoryReindexStoreRequestedAtRejectsEmptyAndBlankScopes(t *testing.T) {
	t.Parallel()

	for name, scopeIDs := range map[string][]string{
		"empty": nil,
		"blank": {"git-repository-scope:a", "  "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := &fake.ExecQueryer{}
			store := maintenancestore.NewRepositoryReindexStore(database)
			if _, err := store.RepositoryReindexRequestedAt(context.Background(), scopeIDs); err == nil {
				t.Fatal("RepositoryReindexRequestedAt() error = nil, want non-nil")
			}
			if got := len(database.Queries); got != 0 {
				t.Fatalf("query count = %d, want 0 (nothing may be read)", got)
			}
		})
	}
}
