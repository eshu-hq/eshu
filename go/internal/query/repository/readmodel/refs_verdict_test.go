// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

// TestValidateSelectedRepositoryRefRejections pins the #12492 verdicts: each
// rejected selector carries its status, stable conflict code, fixed message,
// the trimmed selector, the indexed commit, and the matched ref's head when
// one matched, so the handler answers a structured 409 without a second read.
func TestValidateSelectedRepositoryRefRejections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	rows := []repository.RepositoryRef{
		{Kind: "branch", Name: "main", HeadSHA: "def", Default: true},
		{Kind: "branch", Name: "v1", HeadSHA: "old"},
		{Kind: "tag", Name: "v1", HeadSHA: "abc"},
	}
	cases := []struct {
		name      string
		store     cov8RefListStore
		requested string
		indexed   string
		want      RefVerdict
	}{
		{
			name:      "no captured refs",
			requested: " main ",
			indexed:   "abc",
			want: RefVerdict{
				Status: 409, Code: RefMetadataUnavailableCode,
				Message:      "repository branch metadata unavailable; selected ref cannot be verified",
				RequestedRef: "main", IndexedRef: "abc",
			},
		},
		{
			name:      "branch head ahead of the indexed commit",
			store:     cov8RefListStore{refs: rows},
			requested: "main",
			indexed:   "abc",
			want: RefVerdict{
				Status: 409, Code: RefNotIndexedCode, Message: "selected ref is not indexed",
				RequestedRef: "main", RequestedRefHeadSHA: "def", IndexedRef: "abc",
			},
		},
		{
			name:      "head sha of an unindexed ref",
			store:     cov8RefListStore{refs: rows},
			requested: "def",
			indexed:   "abc",
			want: RefVerdict{
				Status: 409, Code: RefNotIndexedCode, Message: "selected ref is not indexed",
				RequestedRef: "def", RequestedRefHeadSHA: "def", IndexedRef: "abc",
			},
		},
		{
			name:      "no commit recorded in the content store",
			store:     cov8RefListStore{refs: rows},
			requested: "main",
			indexed:   "",
			want: RefVerdict{
				Status: 409, Code: RefNotIndexedCode, Message: "selected ref is not indexed",
				RequestedRef: "main", RequestedRefHeadSHA: "def",
			},
		},
		{
			name:      "every same-named ref is stale reports the first",
			store:     cov8RefListStore{refs: rows},
			requested: "v1",
			indexed:   "zzz",
			want: RefVerdict{
				Status: 409, Code: RefNotIndexedCode, Message: "selected ref is not indexed",
				RequestedRef: "v1", RequestedRefHeadSHA: "old", IndexedRef: "zzz",
			},
		},
		{
			name:      "matched ref without a recorded head stays a conflict",
			store:     cov8RefListStore{refs: []repository.RepositoryRef{{Kind: "branch", Name: "legacy"}}},
			requested: "legacy",
			indexed:   "abc",
			want: RefVerdict{
				Status: 409, Code: RefNotIndexedCode, Message: "selected ref is not indexed",
				RequestedRef: "legacy", IndexedRef: "abc",
			},
		},
		{
			name:      "unknown ref",
			store:     cov8RefListStore{refs: rows},
			requested: "nope",
			indexed:   "abc",
			want:      RefVerdict{Status: 404, Message: "ref not found", RequestedRef: "nope", IndexedRef: "abc"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ValidateSelectedRepositoryRef(ctx, tc.store, "repo-1", tc.requested, tc.indexed)
			if err != nil {
				t.Fatalf("ValidateSelectedRepositoryRef() error = %v, want nil", err)
			}
			if got != tc.want {
				t.Fatalf("verdict = %+v, want %+v", got, tc.want)
			}
			if !got.Rejected() {
				t.Fatalf("Rejected() = false for %+v, want true", got)
			}
		})
	}

	// A branch and a tag share the name v1: the stale branch sorts first, but
	// the tag sits at the indexed commit, so the selector is served.
	verdict, err := ValidateSelectedRepositoryRef(ctx, cov8RefListStore{refs: rows}, "repo-1", "v1", "abc")
	if err != nil || verdict.Rejected() {
		t.Fatalf("same-named ref at the indexed commit = %+v, %v; want accepted, nil", verdict, err)
	}
}

// TestRefVerdictConflictDetails pins the 409 packet: requested_ref and
// indexed_ref are always present, and requested_ref_head_sha only when the
// selector matched a captured ref.
func TestRefVerdictConflictDetails(t *testing.T) {
	t.Parallel()

	matched := RefVerdict{RequestedRef: "main", RequestedRefHeadSHA: "def", IndexedRef: "abc"}.ConflictDetails()
	wantMatched := map[string]any{"requested_ref": "main", "requested_ref_head_sha": "def", "indexed_ref": "abc"}
	if !reflect.DeepEqual(matched, wantMatched) {
		t.Errorf("matched details = %#v, want %#v", matched, wantMatched)
	}
	unmatched := RefVerdict{RequestedRef: "main"}.ConflictDetails()
	wantUnmatched := map[string]any{"requested_ref": "main", "indexed_ref": ""}
	if !reflect.DeepEqual(unmatched, wantUnmatched) {
		t.Errorf("unmatched details = %#v, want %#v", unmatched, wantUnmatched)
	}
	if (RefVerdict{}).Rejected() {
		t.Error("zero verdict Rejected() = true, want false")
	}
}

// TestRefConflictCodes pins the closed code constants the OpenAPI schema enumerates.
func TestRefConflictCodes(t *testing.T) {
	t.Parallel()

	if RefNotIndexedCode != "ref_not_indexed" || RefMetadataUnavailableCode != "ref_metadata_unavailable" {
		t.Fatalf("conflict codes = (%q, %q), want (ref_not_indexed, ref_metadata_unavailable)", RefNotIndexedCode, RefMetadataUnavailableCode)
	}
}
