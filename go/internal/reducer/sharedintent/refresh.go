// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import (
	contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

const (
	// RepoRefreshIntentType identifies per-repo refresh intents.
	RepoRefreshIntentType = contractintent.RepoRefreshIntentType
	// RepoRefreshAction is the refresh action for per-repo refresh intents.
	RepoRefreshAction = contractintent.RepoRefreshAction
	// RetractViaRefreshKey marks per-edge rows fenced behind their paired refresh intent.
	RetractViaRefreshKey = contractintent.RetractViaRefreshKey
)

// RepoWideRetractRefreshPartitionKey is the whole-scope partition key the
// per-repo refresh intent is emitted under and that the worker reconstructs to
// fence a per-edge row. A whole-scope key hashes to exactly one partition, so a
// repo's single repo-wide retract is owned by one partition lease and cannot
// race itself. Emission and the fence MUST build the key identically, so they
// share this helper.
var RepoWideRetractRefreshPartitionKey = contractintent.RepoWideRetractRefreshPartitionKey

// DeltaScopeRepositorySet indexes the repositories a delta scope reports as
// being on a delta generation. The fenced repo-wide-retract domains
// (inheritance, rationale, SQL relationships, shell exec) build it once per
// refresh-intent batch and hand it to [ApplyRepoRefreshDeltaScope] per
// repository, so the gate stays O(1) per repository.
func DeltaScopeRepositorySet(repositoryIDs []string) map[string]struct{} {
	if len(repositoryIDs) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(repositoryIDs))
	for _, repositoryID := range repositoryIDs {
		set[repositoryID] = struct{}{}
	}
	return set
}

// ApplyRepoRefreshDeltaScope stamps the delta retract scope onto one
// repository's repo-wide refresh payload.
//
// The gate is membership in deltaRepositoryIDs -- the repositories whose
// repository fact carried delta_generation this cycle. It is deliberately NOT
// the scope-wide hasDelta flag, and deliberately NOT "this repository has
// qualified paths". All three readings differ, and two of them are wrong
// (#6216):
//
//   - On a delta generation, ALWAYS delta-scoped, even with an empty path list.
//     The collector replaces the discovered file set with the changed targets
//     alone on a delta sync (resolveNativeSnapshotFileSetForTargets,
//     collector/repo/git/snapshot_native.go), so the generation carries
//     content-entity facts for the CHANGED files only and the per-edge intents
//     re-create only those files' edges. Widening such a repository's retract to
//     the whole repository deletes every UNCHANGED file's edge with nothing left
//     to restore it: silent wrong graph, no error, no dead letter. An empty list
//     instead reaches collectDeltaFilePaths
//     (storage/cypher/edge/writer/retract_scope.go), which rejects it with a
//     typed UnusableDeltaScopeError before any statement runs; the
//     shared-projection worker then quarantines that refresh intent into
//     shared_projection_unroutable_intents and completes it (#10069). That
//     durable row is the intended outcome -- a dead letter an operator can see
//     beats a graph that quietly lost edges -- and completing the refresh opens
//     the fence for the repo's per-edge rows on the next cycle. A repository
//     reaches this state when its changed paths cannot be qualified: no
//     local_path on the repository fact, or a symlinked repos root whose
//     targets normalizeSnapshotRelativePaths drops.
//
//   - On a FULL generation, never delta-scoped, even when a delta-generation
//     repository shares the scope. hasDelta is scope-wide, so gating on it would
//     scope a full-generation repository's retract to a sibling's changed paths
//     and leave its removed-file edges behind. Its own generation re-emits every
//     file, so the repo-wide retract is the correct scope for it.
func ApplyRepoRefreshDeltaScope(
	payload map[string]any,
	repoID string,
	deltaRepositoryIDs map[string]struct{},
	filePathsByRepoID map[string][]string,
) {
	if _, onDeltaGeneration := deltaRepositoryIDs[repoID]; !onDeltaGeneration {
		return
	}
	filePaths := filePathsByRepoID[repoID]
	payload["delta_projection"] = true
	payload["delta_file_paths"] = append(make([]string, 0, len(filePaths)), filePaths...)
}

// IsRepoRefreshRow reports whether a row is a per-repo refresh intent.
var IsRepoRefreshRow = contractintent.IsRepoRefreshRow

// MarkRowsRetractViaRefresh stamps the retract_via_refresh marker on every
// per-edge row so the worker fences them behind their paired repo refresh
// intent. It is applied at emission, right where the refresh intents are
// built, so the marker and the refresh intent are always emitted together.
var MarkRowsRetractViaRefresh = contractintent.MarkRowsRetractViaRefresh

// SplitRepoRefreshRows separates per-repo refresh rows from per-edge rows,
// preserving order. A refresh row carries no edge target, so callers exempt
// it from the endpoint-presence (terminal) gate that would otherwise drain
// it with no edge and never run its repo-wide retract.
var SplitRepoRefreshRows = contractintent.SplitRepoRefreshRows

// DomainHasRepoWideRetract reports whether a domain owns its retract at the
// repository (or whole-repo delta) level rather than per partition. These
// domains emit per-edge partition keys, so their edges spread across
// partitions; the generic worker would otherwise issue the same scope-wide
// retract once per partition and wipe sibling partitions' just-written edges
// within a cycle (#2910). The retract suppression (#2898) routes the single
// retract through a per-repo refresh intent and fences per-edge writes
// behind it.
var DomainHasRepoWideRetract = contractintent.DomainHasRepoWideRetract

// RepoWideRetractDomains returns every domain whose retract the per-repo
// refresh intent owns, sorted, so another package can check its own handling
// of that set against this one instead of re-enumerating it. It reads the
// same map [DomainHasRepoWideRetract] does, so the two cannot disagree.
var RepoWideRetractDomains = contractintent.RepoWideRetractDomains
