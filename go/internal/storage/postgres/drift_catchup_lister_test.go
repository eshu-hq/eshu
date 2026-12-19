// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes
// proves the issue #5593 / #12322 lister: it scans the SAME active
// state_snapshot:* set listActiveStateSnapshotScopes (bootstrap Phase 3.5)
// scans, translated into projector.PendingConfigStateDriftScope, using keyset
// pagination (`scope_id > $1`) bounded by `LIMIT $2`. Also proves the query
// repeats the migration-091 partial index predicate word for word with the
// scope_kind literal inlined (not bound, avoiding forced-generic-plan fallback)
// and without COLLATE "C".
func TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"state_snapshot:s3:hash-2", "gen-state-2"},
				{"state_snapshot:s3:hash-3", "gen-state-3"},
			}},
		},
	}
	store := NewIngestionStore(db)

	scopes, err := store.ListActiveStateSnapshotScopes(context.Background(), "state_snapshot:s3:hash-1", 500)
	if err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}

	want := []projector.PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-state-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-state-3"},
	}
	if len(scopes) != len(want) {
		t.Fatalf("ListActiveStateSnapshotScopes() = %#v, want %#v", scopes, want)
	}
	for i := range want {
		if scopes[i] != want[i] {
			t.Fatalf("scopes[%d] = %#v, want %#v", i, scopes[i], want[i])
		}
	}

	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "state_snapshot:s3:hash-1" || got[1] != 500 {
		t.Fatalf("query args = %#v, want [%q, 500]", got, "state_snapshot:s3:hash-1")
	}
	query := db.queries[0].query
	if strings.Contains(query, "LIKE") {
		t.Fatalf("query = %q, want no LIKE predicate -- must filter on the indexed scope_kind equality", query)
	}
	if strings.Contains(strings.ToUpper(query), "COLLATE") {
		t.Fatalf("query = %q, want no COLLATE clause (migration 091 index uses default collation)", query)
	}
	wantPredicate := "WHERE scope_kind = '" + string(scope.KindStateSnapshot) + "' AND active_generation_id IS NOT NULL"
	if !strings.Contains(query, wantPredicate) {
		t.Fatalf("query = %q, want migration-091 partial index predicate %q", query, wantPredicate)
	}
	for _, wantClause := range []string{"AND scope_id > $1", "ORDER BY scope_id ASC", "LIMIT $2"} {
		if !strings.Contains(query, wantClause) {
			t.Fatalf("query = %q, want clause %q", query, wantClause)
		}
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit
// proves a caller-supplied zero/negative limit falls back to
// defaultCatchUpListLimit rather than sending an invalid or unbounded LIMIT.
func TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 0); err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "" || got[1] != defaultCatchUpListLimit {
		t.Fatalf("query args = %#v, want [\"\", %d] (default limit)", got, defaultCatchUpListLimit)
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase proves the
// lister fails closed instead of panicking when constructed without a DB.
func TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase(t *testing.T) {
	t.Parallel()

	var store IngestionStore
	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("nil DB: error = nil, want non-nil")
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError proves a scan
// failure is surfaced, not swallowed.
func TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: errors.New("scan boom")}},
	}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("error = nil, want non-nil")
	}
}
