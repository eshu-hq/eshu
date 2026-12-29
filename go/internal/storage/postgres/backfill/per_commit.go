// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// BackfillRelationshipEvidenceForNewRepositories discovers and persists
// relationship evidence for repositories the current generation newly
// onboarded. The caller supplies the freshly loaded catalog: the root commit
// path loads it through its catalog loader and passes its own relationship
// store as the evidence sink, so this function stays free of root-owned
// collaborators. A nil evidence store or an empty new-repository set is a
// no-op.
//
// The scope bounding contract is unchanged from the root implementation:
// discovery runs over the onboarding delta plus its inbound GCP sources and
// ArgoCD config repos (see BackfillScopedCatalog), never the whole fleet.
//
// The fact load and discovery run through DiscoverNewRepositoryEvidence,
// which on the PageConnProvider leg never holds a read transaction across
// client-side processing (issue #11460): production callers run the load on
// a dedicated connection outside any long-lived transaction, so the evidence
// write below is the only work that holds the caller's transaction.
func BackfillRelationshipEvidenceForNewRepositories(
	ctx context.Context,
	queryer db.Queryer,
	evidenceStore EvidenceStore,
	generationID string,
	catalog []relationships.CatalogEntry,
	knownRepoIDs map[string]struct{},
	currentGenerationRepoIDs map[string]struct{},
) error {
	if evidenceStore == nil || len(currentGenerationRepoIDs) == 0 {
		return nil
	}
	if len(newBackfillRepoIDs(currentGenerationRepoIDs, knownRepoIDs)) == 0 {
		return nil
	}

	evidence, err := DiscoverNewRepositoryEvidence(
		ctx, queryer, catalog, knownRepoIDs, currentGenerationRepoIDs,
	)
	if err != nil {
		return err
	}
	if len(evidence) == 0 {
		return nil
	}
	if err := evidenceStore.UpsertEvidenceFacts(ctx, generationID, evidence); err != nil {
		return fmt.Errorf("persist backfilled relationship evidence: %w", err)
	}

	return nil
}

// DiscoverNewRepositoryEvidence discovers the relationship evidence for
// repositories the current generation newly onboarded, without persisting
// it. It is the read half of BackfillRelationshipEvidenceForNewRepositories,
// split out so the per-commit path can run the bounded fact load and the
// in-memory discovery outside any long-lived transaction (issue #11460): the
// unbounded loaders page through short per-page transactions and release
// each one before the next page begins, so no snapshot is ever held across
// the client-side DiscoverEvidence pass. Callers run the returned evidence
// through their own short write transaction.
func DiscoverNewRepositoryEvidence(
	ctx context.Context,
	queryer db.Queryer,
	catalog []relationships.CatalogEntry,
	knownRepoIDs map[string]struct{},
	currentGenerationRepoIDs map[string]struct{},
) ([]relationships.EvidenceFact, error) {
	ctx = ensureBackfillApplicationName(ctx, BackfillApplicationNamePerCommit)

	newRepoIDs := newBackfillRepoIDs(currentGenerationRepoIDs, knownRepoIDs)
	if len(newRepoIDs) == 0 {
		return nil, nil
	}

	// Derive payload anchors from only the newly onboarded repositories' catalog
	// aliases (issue #3570) and load just the latest-generation content, file, and
	// gcp_cloud_relationship facts whose payload could reference one of them, plus
	// the always-loaded ArgoCD-shaped facts and their config files. This
	// replaces an O(all-repos) full-corpus fact load that shipped every
	// repository's facts on every onboarding commit even though the scoped catalog
	// could only match the onboarding delta. The anchor predicate is a provable
	// superset of the facts DiscoverEvidence could match against newRepoCatalog, so
	// no evidence is dropped. If no anchors exist (the new repos have no usable
	// aliases) no fact can match, so the backfill short-circuits.
	newRepoCatalog := RepositoryScopedCatalog(catalog, newRepoIDs)
	activeFacts, err := LoadAnchorScopedRelationshipFacts(ctx, queryer, newRepoCatalog, catalog)
	if err != nil {
		return nil, fmt.Errorf("load anchor-scoped facts for relationship backfill: %w", err)
	}
	if len(activeFacts) == 0 {
		return nil, nil
	}

	// Scope the catalog matcher to only the repositories this generation
	// onboarded (issue #3500) plus the source repos of any gcp_cloud_relationship
	// fact targeting them. DiscoverEvidence is a pure function of
	// (envelopes, catalog); for content-derived evidence every emitted
	// EvidenceFact.TargetRepoID is a catalog entry, so a new-repo-scoped catalog
	// reproduces exactly what the prior full-catalog discovery produced and then
	// discarded via filterEvidenceByTargetRepo — minus the O(all-repos) matcher
	// build and the post-filter pass. GCP relationship facts are the exception:
	// discoverGCPCloudRelationshipEvidence resolves the SOURCE resource against
	// the catalog before the target, so an old-source -> new-target edge needs the
	// source repo's catalog entry too. BackfillScopedCatalog adds exactly those
	// source entries (scoped to facts whose target is a new repo), never the whole
	// fleet.
	scopedCatalog := BackfillScopedCatalog(catalog, activeFacts, newRepoIDs)
	if len(scopedCatalog) == 0 {
		return nil, nil
	}
	return relationships.DedupeEvidenceFacts(
		facts.MustRelationshipDiscoverer().DiscoverEvidence(activeFacts, scopedCatalog),
	), nil
}

// newBackfillRepoIDs returns the onboarded repository IDs the current
// generation newly introduces: present in the current generation, absent from
// the known set.
func newBackfillRepoIDs(
	currentGenerationRepoIDs, knownRepoIDs map[string]struct{},
) map[string]struct{} {
	newRepoIDs := make(map[string]struct{})
	for repoID := range currentGenerationRepoIDs {
		if _, exists := knownRepoIDs[repoID]; exists {
			continue
		}
		newRepoIDs[repoID] = struct{}{}
	}
	return newRepoIDs
}

// BackfillScopedCatalog returns the catalog entries the per-commit relationship
// backfill must match against: every newly onboarded repository, plus the source
// repositories of any supported gcp_cloud_relationship fact whose target is one
// of those new repositories (issue #3500), plus the config repositories any
// loaded ArgoCD ApplicationSet's git generator targets (issue #3570), the control
// repository included when the generator reads it (#7778).
//
// Most content-derived evidence (Terraform, Helm, Kustomize, ...) carries its
// source repo in the fact envelope and only catalog-matches the target, so a
// new-repo-scoped catalog suffices. Two relationship classes resolve an
// intermediate repository against the catalog before the target and so need that
// intermediate entry present even though it is not a new repo:
//
//   - GCP relationship facts: discoverGCPCloudRelationshipEvidence first requires
//     a unique catalog match for the SOURCE resource and only then matches the
//     target, so an old-source -> new-target edge resolves to nothing unless the
//     source repo's catalog entry is present. ResolveGCPRelationshipRepoLinks
//     adds only the source entries that feed a new target.
//   - ArgoCD ApplicationSet deploy edges: discoverArgoCDDocumentEvidence first
//     catalog-matches the git generator's config repoURL, then renders the deploy
//     repoURL from that config repo's files; the deploy edge resolves to nothing
//     unless the config repo's catalog entry is present.
//     ResolveArgoCDGeneratorConfigRepos adds those config repo entries. Adding a
//     config repo cannot create a spurious edge: a deploy target must still be a
//     catalog entry. The config repo can itself be a target, through discovery and
//     self-reference evidence, which is true evidence. The only hard skip is a
//     template source that resolves to the control repo.
//
// The scope therefore stays bounded to the onboarding delta plus its inbound GCP
// sources and ArgoCD config repos, never the whole fleet, preserving the
// scope-bounding performance win.
func BackfillScopedCatalog(
	catalog []relationships.CatalogEntry,
	activeFacts []facts.Envelope,
	newRepoIDs map[string]struct{},
) []relationships.CatalogEntry {
	if len(catalog) == 0 || len(newRepoIDs) == 0 {
		return nil
	}

	scopeRepoIDs := make(map[string]struct{}, len(newRepoIDs))
	for repoID := range newRepoIDs {
		scopeRepoIDs[repoID] = struct{}{}
	}
	for _, link := range facts.MustRelationshipDiscoverer().ResolveGCPRelationshipRepoLinks(activeFacts, catalog) {
		if _, targetIsNew := newRepoIDs[link.TargetRepoID]; !targetIsNew {
			continue
		}
		scopeRepoIDs[link.SourceRepoID] = struct{}{}
	}
	for _, ref := range facts.MustRelationshipDiscoverer().ResolveArgoCDGeneratorConfigRepos(activeFacts, catalog) {
		scopeRepoIDs[ref.ConfigRepoID] = struct{}{}
	}

	return RepositoryScopedCatalog(catalog, scopeRepoIDs)
}

// RepositoryScopedCatalog returns the subset of catalog entries whose RepoID is
// in repoIDs, preserving each entry's aliases verbatim. It is the scope-bounded
// matcher input for the per-commit relationship backfill (issue #3500): the
// matcher and the per-fact match cost scale with the onboarding delta, not the
// fleet size, while correlation truth is unchanged because DiscoverEvidence
// already keys every emitted EvidenceFact.TargetRepoID to a catalog entry.
func RepositoryScopedCatalog(
	catalog []relationships.CatalogEntry,
	repoIDs map[string]struct{},
) []relationships.CatalogEntry {
	if len(catalog) == 0 || len(repoIDs) == 0 {
		return nil
	}

	scoped := make([]relationships.CatalogEntry, 0, len(repoIDs))
	for _, entry := range catalog {
		if _, ok := repoIDs[entry.RepoID]; !ok {
			continue
		}
		scoped = append(scoped, entry)
	}
	return scoped
}

func filterEvidenceByTargetRepo(
	evidence []relationships.EvidenceFact,
	targetRepoIDs map[string]struct{},
) []relationships.EvidenceFact {
	if len(evidence) == 0 || len(targetRepoIDs) == 0 {
		return nil
	}

	filtered := make([]relationships.EvidenceFact, 0, len(evidence))
	for _, fact := range evidence {
		if _, ok := targetRepoIDs[fact.TargetRepoID]; !ok {
			continue
		}
		filtered = append(filtered, fact)
	}
	return filtered
}
