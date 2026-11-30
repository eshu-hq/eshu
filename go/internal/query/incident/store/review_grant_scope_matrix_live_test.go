// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Scoped negative matrix for the incident review grant (#11871). Every case
// must read zero rows for a scoped caller: the grant-before-LIMIT bridge
// fails closed on tombstoned, inactive, cross-scope, mismatched, blank,
// link-less, ambiguous, and empty-slug evidence, and on grants that name no
// repository. On the pre-fix tree the scoped read returns nil, so these pass
// vacuously; their force lands on the fixed tree, where an over-broad bridge
// would leak exactly these rows.

package store

import (
	"context"
	"testing"
)

// scopedPullRequestCount reads one commit's PRs for a scoped caller.
func scopedPullRequestCount(t *testing.T, store PostgresIncidentContextStore, repositories, scopes []string, sha string) int {
	t.Helper()
	rows, err := store.readIncidentPullRequestsByCommit(scopedRuntimeContext(repositories, scopes), sha)
	if err != nil {
		t.Fatalf("scoped pull requests for %s: %v", sha, err)
	}
	return len(rows)
}

// scopedWorkItemCount reads one issue key's records for a scoped caller.
func scopedWorkItemCount(t *testing.T, store PostgresIncidentContextStore, repositories, scopes []string, key string) int {
	t.Helper()
	rows, err := store.readIncidentWorkItemsByKeys(scopedRuntimeContext(repositories, scopes), []string{key})
	if err != nil {
		t.Fatalf("scoped work items for %s: %v", key, err)
	}
	return len(rows)
}

func TestReviewGrantScopeMatrixPullRequests(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)

	for _, tc := range []struct {
		name         string
		repositories []string
		scopes       []string
		sha          string
		want         int
	}{
		// The grant names the other seeded repository, so the same commit
		// selects the 26 out-of-grant billing rows, never the payments row.
		{name: "out-of-grant repo selects its own rows", repositories: []string{ids.billing}, sha: reviewGrantSHAPos, want: incidentRuntimeEvidenceLimit + 1},
		// The scope half of the bridge: a grant on scope A (no repo id)
		// authorizes the payments row through its repository fact's scope.
		{name: "scope grant authorizes through fact scope", scopes: []string{reviewGrantScopeA}, sha: reviewGrantSHAPos, want: 1},
		// Two live repository facts claim one slug, so even the granted
		// claimant withholds: the row cannot name its repository.
		{name: "slug ambiguity withholds", repositories: []string{ids.ambigA}, sha: reviewGrantSHAAmbg, want: 0},
		{name: "slug ambiguity withholds for the other claimant", repositories: []string{ids.ambigB}, sha: reviewGrantSHAAmbg, want: 0},
		{name: "slug ambiguity withholds on scope grant", scopes: []string{reviewGrantScopeAmbA}, sha: reviewGrantSHAAmbg, want: 0},
		// A tombstoned repository fact is not a live bridge.
		{name: "tombstoned repository fact", repositories: []string{ids.tomb}, sha: reviewGrantSHATomb, want: 0},
		{name: "tombstoned repository fact on scope grant", scopes: []string{reviewGrantScopeTomb}, sha: reviewGrantSHATomb, want: 0},
		// A repository fact outside the active generation is not live.
		{name: "inactive generation repository fact", repositories: []string{ids.old}, sha: reviewGrantSHAOld, want: 0},
		// A grant on a scope with no repository fact authorizes nothing.
		{name: "non-repo scope grant", scopes: []string{reviewGrantScopeNoRepo}, sha: reviewGrantSHAPos, want: 0},
		// The blank-name PR matches no repository fact slug.
		{name: "unrelated grant sees nothing", repositories: []string{ids.tomb}, sha: reviewGrantSHAPos, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scopedPullRequestCount(t, store, tc.repositories, tc.scopes, tc.sha); got != tc.want {
				t.Fatalf("scoped pull requests = %d rows, want %d", got, tc.want)
			}
		})
	}
}

func TestReviewGrantScopeMatrixWorkItems(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)

	for _, tc := range []struct {
		name         string
		repositories []string
		scopes       []string
		key          string
		want         int
	}{
		// The grant names the other repository: only its 26 linked rows.
		{name: "out-of-grant repo selects its own rows", repositories: []string{ids.billing}, key: "PAY-1", want: incidentRuntimeEvidenceLimit + 1},
		// The bridge joins on provider_work_item_id, never work_item_key:
		// a live link for another issue does not authorize this record.
		{name: "key-only mismatch", repositories: []string{ids.payments}, key: "PAY-5", want: 0},
		// A tombstoned link is not live.
		{name: "tombstoned link", repositories: []string{ids.payments}, key: "PAY-2", want: 0},
		// A record and link outside the active generation are not live.
		{name: "inactive generation link", repositories: []string{ids.old}, key: "PAY-3", want: 0},
		// The link must live in the record's own scope and generation.
		{name: "cross-scope link", repositories: []string{ids.payments}, key: "PAY-4", want: 0},
		{name: "cross-scope link on billing grant", repositories: []string{ids.billing}, key: "PAY-4", want: 0},
		// A blank provider_work_item_id joins nothing: '' must not equal ''.
		{name: "blank identity", repositories: []string{ids.payments}, key: "PAY-6", want: 0},
		// A record with no link stays invisible to scoped tokens.
		{name: "no link", repositories: []string{ids.payments}, key: "PAY-7", want: 0},
		// A scope-only grant names no linked repository.
		{name: "non-repo scope grant", scopes: []string{reviewGrantScopeNoRepo}, key: "PAY-1", want: 0},
		{name: "record scope grant without repo grant", scopes: []string{reviewGrantScopeA}, key: "PAY-1", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scopedWorkItemCount(t, store, tc.repositories, tc.scopes, tc.key); got != tc.want {
				t.Fatalf("scoped work items = %d rows, want %d", got, tc.want)
			}
		})
	}
}

// TestReviewGrantPrelimitEmptyGrantReadsNothing pins the scoped fail-closed
// boundary at the store seam: a scoped caller with no grant reads nil
// without error.
func TestReviewGrantPrelimitEmptyGrantReadsNothing(t *testing.T) {
	ctx, db := openReviewGrantProofDB(t)
	ids := canonicalReviewGrantIDs(t)
	seedReviewGrantCorpus(t, ctx, db, ids)
	store := NewStore(db)
	empty := scopedRuntimeContext(nil, nil)

	edges, err := store.readIncidentReviewWorkItemEvidence(empty, commitEdges(reviewGrantSHAPos))
	if err != nil || edges != nil {
		t.Fatalf("empty-grant review evidence = %v, %v; want nil, nil", edges, err)
	}
	if rows, err := store.readIncidentPullRequestsByCommit(empty, reviewGrantSHAPos); err != nil || rows != nil {
		t.Fatalf("empty-grant pull requests = %v, %v; want nil, nil", rows, err)
	}
	if rows, err := store.readIncidentWorkItemsByKeys(context.Background(), []string{"PAY-1"}); err != nil || len(rows) == 0 {
		t.Fatalf("unscoped work items = %d rows, %v; want the full page", len(rows), err)
	}
}
