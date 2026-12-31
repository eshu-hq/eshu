// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestDeferredCatalogFingerprintStable asserts the fingerprint is a pure,
// deterministic function of the two catalog-derived arrays: the same arrays,
// even when supplied in different orders (simulating non-deterministic
// upstream map/slice iteration), always produce the same digest.
func TestDeferredCatalogFingerprintStable(t *testing.T) {
	t.Parallel()

	a := DeferredScopedFactQueryParams{
		NonRepoIDLike: array.StringArray{"%alpha%", "%beta%", "%gamma%"},
		RepoIDValues:  array.StringArray{"repo-a", "repo-b", "repo-c"},
	}
	// Same content, different order.
	b := DeferredScopedFactQueryParams{
		NonRepoIDLike: array.StringArray{"%gamma%", "%alpha%", "%beta%"},
		RepoIDValues:  array.StringArray{"repo-c", "repo-a", "repo-b"},
	}

	fpA := DeferredCatalogFingerprint(a)
	fpB := DeferredCatalogFingerprint(b)
	if fpA != fpB {
		t.Fatalf("fingerprint is not order-insensitive: fpA=%q fpB=%q", fpA, fpB)
	}
	if fpA == "" {
		t.Fatal("fingerprint must not be empty for a non-empty catalog")
	}
}

// TestDeferredCatalogFingerprintChangesOnCatalogEdit proves the fingerprint
// flips whenever ANY element is added, removed, or renamed in either array —
// the exact invalidation signal a repo onboard/rename/remove must produce (see
// the design note in ingestion_backfill_partition_memo_fingerprint.go). Each
// subtest mutates exactly one element relative to a shared baseline.
func TestDeferredCatalogFingerprintChangesOnCatalogEdit(t *testing.T) {
	t.Parallel()

	baseline := DeferredScopedFactQueryParams{
		NonRepoIDLike: array.StringArray{"%alpha%", "%beta%"},
		RepoIDValues:  array.StringArray{"repo-a", "repo-b"},
		remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
	}
	baselineFP := DeferredCatalogFingerprint(baseline)

	cases := map[string]DeferredScopedFactQueryParams{
		"added_non_repo_id_term": {
			NonRepoIDLike: array.StringArray{"%alpha%", "%beta%", "%gamma%"},
			RepoIDValues:  array.StringArray{"repo-a", "repo-b"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
		},
		"removed_non_repo_id_term": {
			NonRepoIDLike: array.StringArray{"%alpha%"},
			RepoIDValues:  array.StringArray{"repo-a", "repo-b"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
		},
		"added_repo_id_value": {
			NonRepoIDLike: array.StringArray{"%alpha%", "%beta%"},
			RepoIDValues:  array.StringArray{"repo-a", "repo-b", "repo-c"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
		},
		"removed_repo_id_value": {
			NonRepoIDLike: array.StringArray{"%alpha%", "%beta%"},
			RepoIDValues:  array.StringArray{"repo-a"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
		},
		"renamed_repo_id_value": {
			NonRepoIDLike: array.StringArray{"%alpha%", "%beta%"},
			RepoIDValues:  array.StringArray{"repo-a", "repo-b-renamed"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://github.com/acme/beta"},
		},
		// #5483 C2: a repository's remote_url change (a mirror migration) moves
		// neither the alias LIKE terms nor the repo_id values, but MUST still
		// flip the fingerprint so the strict Flux cross-repo resolver's
		// changed input re-triggers deferred re-discovery.
		"changed_remote_url": {
			NonRepoIDLike: array.StringArray{"%alpha%", "%beta%"},
			RepoIDValues:  array.StringArray{"repo-a", "repo-b"},
			remoteURLs:    array.StringArray{"https://github.com/acme/alpha", "https://gitlab.example.com/acme/beta"},
		},
	}

	for name, mutated := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fp := DeferredCatalogFingerprint(mutated)
			if fp == baselineFP {
				t.Fatalf("mutation %q did not change the fingerprint (baseline=%q got=%q)", name, baselineFP, fp)
			}
		})
	}
}

// TestDeferredCatalogFingerprintEmptyParams proves an empty catalog still
// produces a stable, non-empty fingerprint distinct from a non-empty one, so
// bootstrap (no memo rows, but also potentially no anchors) never collides with
// a real catalog's digest.
func TestDeferredCatalogFingerprintEmptyParams(t *testing.T) {
	t.Parallel()

	empty := DeferredScopedFactQueryParams{}
	fp := DeferredCatalogFingerprint(empty)
	if fp == "" {
		t.Fatal("fingerprint must not be empty even for empty params")
	}

	nonEmpty := DeferredScopedFactQueryParams{
		RepoIDValues: array.StringArray{"repo-a"},
	}
	if DeferredCatalogFingerprint(nonEmpty) == fp {
		t.Fatal("empty and non-empty params must not collide")
	}
}

// TestDeferredCatalogFingerprintIncludesDiscoveryLogicVersion pins #13678:
// bumping RelationshipDiscoveryLogicVersion must move DeferredCatalogFingerprint
// so unchanged repository partitions re-run DiscoverEvidence under tightened
// match rules instead of staying pinned on stale pre-fix memos.
func TestDeferredCatalogFingerprintIncludesDiscoveryLogicVersion(t *testing.T) {
	t.Parallel()

	if RelationshipDiscoveryLogicVersion < 2 {
		t.Fatalf("RelationshipDiscoveryLogicVersion = %d, want >= 2", RelationshipDiscoveryLogicVersion)
	}
	params := DeferredScopedFactQueryParams{
		NonRepoIDLike: array.StringArray{"%alpha%"},
		RepoIDValues:  array.StringArray{"repo-a"},
		remoteURLs:    array.StringArray{"https://github.com/acme/alpha"},
	}
	v1 := deferredCatalogFingerprintWithVersion(params, 1)
	vCurrent := DeferredCatalogFingerprint(params)
	vNext := deferredCatalogFingerprintWithVersion(params, RelationshipDiscoveryLogicVersion+1)
	if v1 == vCurrent {
		t.Fatalf("fingerprint did not change between discovery logic version 1 and %d: %q", RelationshipDiscoveryLogicVersion, vCurrent)
	}
	if vCurrent == vNext {
		t.Fatalf("fingerprint did not change between discovery logic version %d and %d: %q", RelationshipDiscoveryLogicVersion, RelationshipDiscoveryLogicVersion+1, vCurrent)
	}
}
