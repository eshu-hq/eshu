// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestIdentitySubjectStoreListAPITokensBySubjectQuerySecurity verifies that the
// SQL for listing a caller's own API tokens by subject hash selects only
// metadata columns (no token_hash, no token value, no password material) and
// that the query is scoped by subject identity.
func TestIdentitySubjectStoreListAPITokensBySubjectQuerySecurity(t *testing.T) {
	t.Parallel()

	q := listLocalIdentityAPITokensBySubjectQuery

	for _, want := range []string{
		"token_id",
		"token_class",
		"issued_at",
		"expires_at",
		"revoked_at",
		// display_label is the real, non-secret operator-facing label
		// persisted for display (issue #3708). Unlike display_handle_hash
		// (a hash, forbidden below), it is safe to return as-is.
		"display_label",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("listLocalIdentityAPITokensBySubjectQuery missing %q", want)
		}
	}

	// Security: raw token hash and display_handle_hash must NOT appear in the
	// list response query. display_handle_hash is SHA-256(display_label) — a
	// hash rendered as a "label" is misleading, so the real display_label
	// column (above) is selected instead (issue #3708).
	for _, forbidden := range []string{
		"token_hash",
		"password_hash",
		"display_handle_hash",
	} {
		if strings.Contains(q, forbidden) {
			t.Errorf("listLocalIdentityAPITokensBySubjectQuery must not expose %q", forbidden)
		}
	}

	// Query must be parameterised by subject.
	if !strings.Contains(q, "$1") {
		t.Error("listLocalIdentityAPITokensBySubjectQuery must accept a subject parameter")
	}
}

// TestIdentitySubjectStoreListAPITokensBySubjectNilDatabase verifies that
// ListAPITokensBySubject with a nil database returns an error.
func TestIdentitySubjectStoreListAPITokensBySubjectNilDatabase(t *testing.T) {
	t.Parallel()

	store := &IdentitySubjectStore{database: nil}
	_, err := store.ListAPITokensBySubject(nil, "", time.Now()) //nolint:staticcheck // intentionally passes nil context to test pre-query validation
	if err == nil {
		t.Fatal("expected error for nil database, got nil")
	}
}

// TestIdentitySubjectStoreListAPITokensBySubjectRejectsBlankInputs verifies that
// blank subject hash or zero asOf are rejected before touching the database.
func TestIdentitySubjectStoreListAPITokensBySubjectRejectsBlankInputs(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := &IdentitySubjectStore{database: db}
	now := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)

	if _, err := store.ListAPITokensBySubject(nil, "", now); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Fatal("expected error for blank subject hash")
	}
	if _, err := store.ListAPITokensBySubject(nil, "subject-hash", time.Time{}); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Fatal("expected error for zero asOf")
	}
}

func TestIdentitySubjectStoreListAPITokensBySubjectPageClampsLimitAndOffset(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		limit      int
		offset     int
		wantLimit  int
		wantOffset int
	}{
		{name: "negative_limit_and_offset", limit: -5, offset: -3, wantLimit: 100, wantOffset: 0},
		{name: "zero_limit_and_offset", limit: 0, offset: 0, wantLimit: 100, wantOffset: 0},
		{name: "min_positive_limit", limit: 1, offset: 3, wantLimit: 1, wantOffset: 3},
		{name: "distinct_limit_and_offset", limit: 7, offset: 3, wantLimit: 7, wantOffset: 3},
		{name: "exact_max_probe_limit", limit: 501, offset: 3, wantLimit: 501, wantOffset: 3},
		{name: "above_max_probe_limit", limit: 502, offset: 3, wantLimit: 501, wantOffset: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			queryer := &fakeQueryer{responses: []fakeRows{{}}}
			store := &IdentitySubjectStore{database: listQueryer{queryer}}
			items, err := store.ListAPITokensBySubjectPage(context.Background(), "subject-hash", now, tc.limit, tc.offset)
			if err != nil {
				t.Fatalf("ListAPITokensBySubjectPage() error = %v", err)
			}
			if len(items) != 0 {
				t.Fatalf("items = %#v, want empty", items)
			}
			if len(queryer.args) != 1 {
				t.Fatalf("queries = %d, want 1", len(queryer.args))
			}
			wantArgs := []any{"subject-hash", tc.wantLimit, tc.wantOffset}
			if !reflect.DeepEqual(queryer.args[0], wantArgs) {
				t.Fatalf("query args = %#v, want %#v", queryer.args[0], wantArgs)
			}
		})
	}
}
