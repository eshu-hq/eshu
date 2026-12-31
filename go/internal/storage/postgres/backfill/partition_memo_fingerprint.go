// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
)

// RelationshipDiscoveryLogicVersion is the version of the cross-repo
// relationship discovery logic (relationships.DiscoverEvidence) baked into
// DeferredCatalogFingerprint. Bump it whenever discovery/matching semantics
// change so existing deferred_backfill_partition_memo rows invalidate and
// unchanged repository partitions re-evaluate under the updated rules instead
// of retaining stale edges.
//
// Version history:
//   - 1: initial catalog-only partition memo fingerprint (#3624, #5483).
//   - 2: reject unresolved Terraform interpolation module sources and tighten
//     local-path bare-token matching against short/generic tokens (#13678).
//   - 3: retract stale TERRAFORM_MODULE_SOURCE evidence rows on fully-loaded
//     partitions so tightened #13678 rules purge pre-fix evidence (#13678).
const RelationshipDiscoveryLogicVersion = 3

// DeferredCatalogFingerprint is a stable digest over the shared catalog-derived
// $1/$2 query parameters (BuildDeferredScopedFactQueryParams) that every
// partition's deferred fact-load query is bound by, plus the catalog's
// normalized RemoteURLs (issue #5483 C2). It is the partition memo gate's
// catalog-change signal (issue #3624 Track 1 / B'): any repository onboard,
// rename, or removal changes the $1 non-repo_id anchor terms or the $2 repo_id
// values, and any repository remote_url change moves the RemoteURL set, each of
// which flips the fingerprint and invalidates every memoized partition for this
// pass, forcing a full reload. Without this signal, a memo keyed only on
// (scope_id, generation_id) would incorrectly skip a partition whose OWN facts
// are unchanged but whose evidence could now resolve (or stop resolving)
// against a DIFFERENT catalog shape — a correctness bug, not merely a missed
// optimization.
//
// RemoteURL is a fingerprint input even though it is NOT a query bind because
// the strict cross-repo Flux resolver (discoverStructuredFluxEvidence) matches
// a manifest's spec.url against each catalog repository's normalized RemoteURL
// by exact equality. A repository whose remote_url changes but whose name/slug
// aliases and repo_id do not (a mirror migration) would otherwise leave the
// fingerprint unchanged and memo-skip the Flux manifest partition, so the
// DEPLOYS_FROM edge would never re-resolve — the source-before-target /
// remote_url-change under-linking gap.
//
// The fingerprint is order-insensitive: it sorts every parameter array before
// hashing, so the same catalog produces the same fingerprint regardless of the
// non-deterministic map/slice iteration order BuildDeferredScopedFactQueryParams
// or its callers may use upstream. It is a pure function of the arrays, not of
// process state, so it is reproducible across pass runs and across processes (a
// requirement for comparing a freshly computed fingerprint against one
// persisted by an earlier pass).
func DeferredCatalogFingerprint(params DeferredScopedFactQueryParams) string {
	return deferredCatalogFingerprintWithVersion(params, RelationshipDiscoveryLogicVersion)
}

func deferredCatalogFingerprintWithVersion(params DeferredScopedFactQueryParams, logicVersion int) string {
	nonRepoIDLike := append([]string(nil), []string(params.NonRepoIDLike)...)
	repoIDValues := append([]string(nil), []string(params.RepoIDValues)...)
	remoteURLs := append([]string(nil), []string(params.remoteURLs)...)
	sort.Strings(nonRepoIDLike)
	sort.Strings(repoIDValues)
	sort.Strings(remoteURLs)

	var builder strings.Builder
	builder.WriteString("DiscoveryLogicVersion:")
	builder.WriteString(strconv.Itoa(logicVersion))
	builder.WriteByte('\x00')
	builder.WriteString("NonRepoIDLike:")
	for _, term := range nonRepoIDLike {
		builder.WriteString(term)
		builder.WriteByte('\x00')
	}
	builder.WriteString("RepoIDValues:")
	for _, value := range repoIDValues {
		builder.WriteString(value)
		builder.WriteByte('\x00')
	}
	builder.WriteString("remoteURLs:")
	for _, value := range remoteURLs {
		builder.WriteString(value)
		builder.WriteByte('\x00')
	}

	sum := sha256.Sum256([]byte(builder.String()))
	return "sha256:" + hex.EncodeToString(sum[:])
}
