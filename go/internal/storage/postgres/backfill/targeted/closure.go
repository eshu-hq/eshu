// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"fmt"
	"sort"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
)

// targetedMaintenanceMaxClosureRounds bounds how many times the closure may
// promote a dependent partition that never committed backward evidence into
// the owed set. Each round adds at least one partition, so the bound caps the
// work one obligation can pull in; exceeding it is an error, never a silent
// truncation of the affected set.
const targetedMaintenanceMaxClosureRounds = 8

// targetedMaintenanceClosure is the input set of one partition-scoped pass.
type targetedMaintenanceClosure struct {
	// owed are the requested partitions whose generation is still the scope's
	// active one, plus every promoted partition.
	owed map[backfill.ScopeGenerationPartition]struct{}
	// promoted are dependent partitions that had no committed
	// backward_evidence phase and were therefore processed as owed.
	promoted []backfill.ScopeGenerationPartition
	// load are the (scope_id, generation_id) partitions whose facts the pass
	// loads through the memo-gated deferred loader: the owed partitions and
	// every partition holding a fact whose evidence touches an owed repository.
	load map[backfill.ScopeGenerationPartition]struct{}
	// affectedRepos are the repositories whose evidence the pass writes and
	// whose partitions it publishes and reopens: the owed repositories and the
	// source repositories of evidence that touches them.
	affectedRepos map[string]backfill.RepositoryGenerationIdentity
	// parked are partitions whose closure fact load breached the fact-load
	// budget (#11536). The pass excludes them from its snapshot and
	// skip-set and holds the obligation when one is owed; their absence
	// from discovery only ever omits sources, never invents them.
	parked map[backfill.ScopeGenerationPartition]struct{}
}

// affectedPartitions returns the distinct active partitions of affectedRepos.
func (c targetedMaintenanceClosure) affectedPartitions() map[backfill.ScopeGenerationPartition]struct{} {
	partitions := make(map[backfill.ScopeGenerationPartition]struct{}, len(c.affectedRepos))
	for _, identity := range c.affectedRepos {
		partitions[backfill.ScopeGenerationPartition{ScopeID: identity.ScopeID, GenerationID: identity.GenerationID}] = struct{}{}
	}
	return partitions
}

// resolveTargetedMaintenanceClosure computes which partitions a pass for the
// owed partitions must load, write, publish and reopen so its result for them
// equals the whole pass's result for them.
//
// Relationship resolution reads only the evidence attached to its own
// generation (crossrepo ListEvidenceFacts by generation), and evidence is
// attached to the SOURCE repository's active generation. So the partitions a
// change to an owed repository R affects are R's own partition and the active
// partitions of the source repositories of evidence whose source or target is
// R. Those sources may live anywhere: another git scope that references R in
// its content, a cloud scope with no repository fact whose GCP relationship
// resolves to some source repository, or an ArgoCD ApplicationSet whose git
// generator reads an owed repository as its external config repo. The
// target-catalog inbound loader (backfill.LoadAnchorScopedRelationshipFacts) is a proven
// superset of the facts that can match R (the #7584 read-side parity proof), so
// grouping its facts by partition and discovering each group's evidence finds
// every such source.
//
// A dependent partition with no committed backward_evidence phase has never
// been processed; publishing its phase without loading its own facts would
// claim evidence that was never derived. Such a partition is promoted into the
// owed set and the closure is recomputed, at most
// targetedMaintenanceMaxClosureRounds times.
func (s Store) resolveTargetedMaintenanceClosure(
	ctx context.Context,
	catalog []relationships.CatalogEntry,
	params backfill.DeferredScopedFactQueryParams,
	hasAnchors bool,
	active map[backfill.ScopeGenerationPartition]struct{},
	remoteState tfremote.TerraformRemoteStateIndex,
) (targetedMaintenanceClosure, backfill.RelationshipFactLoadStats, error) {
	// The inbound anchor load and the owned-partition loads below run the
	// shared backfill loaders; name them as the targeted path (#11460).
	ctx = backfill.WithBackfillApplicationName(ctx, backfill.BackfillApplicationNameTargeted)
	closure := targetedMaintenanceClosure{owed: make(map[backfill.ScopeGenerationPartition]struct{}, len(active))}
	for partition := range active {
		closure.owed[partition] = struct{}{}
	}
	var inboundStats backfill.RelationshipFactLoadStats

	for round := 0; ; round++ {
		if round >= targetedMaintenanceMaxClosureRounds {
			return closure, inboundStats, fmt.Errorf("%w: %d rounds, owed=%d",
				ErrTargetedMaintenanceClosureTooDeep, targetedMaintenanceMaxClosureRounds, len(closure.owed))
		}
		owedRepos, err := loadActiveRepositoryGenerationsForPartitions(ctx, s.Backfill.DB, sortedPartitions(closure.owed))
		if err != nil {
			return closure, inboundStats, fmt.Errorf("load owed repository generations: %w", err)
		}
		load := make(map[backfill.ScopeGenerationPartition]struct{}, len(closure.owed))
		sourceRepoIDs := make(map[string]struct{}, len(owedRepos))
		for partition := range closure.owed {
			load[partition] = struct{}{}
		}
		for repoID := range owedRepos {
			sourceRepoIDs[repoID] = struct{}{}
		}
		// terraform_remote_state readers touching an owed repository (#12701),
		// forward and reverse. They resolve from the canonical index, not from
		// loaded facts, so they are found with or without catalog anchors.
		remoteStateReaders := remoteStateClosureReaders(remoteState, owedRepos)
		storedReaders, err := loadStoredRemoteStateReaders(ctx, s.Backfill.DB, remoteState, owedRepos)
		if err != nil {
			return closure, inboundStats, err
		}
		for repoID := range storedReaders {
			remoteStateReaders[repoID] = struct{}{}
		}
		for repoID := range remoteStateReaders {
			sourceRepoIDs[repoID] = struct{}{}
		}

		// Evidence derived from the owed partitions' own facts: every source of
		// it is affected, including a source repository that a cloud-scope fact
		// in an owed partition resolves to.
		var skippedByMemo map[backfill.ScopeGenerationPartition]struct{}
		owedToLoad := partitionsOutside(sortedPartitions(closure.owed), closure.parked)
		if hasAnchors && len(owedToLoad) > 0 {
			var ownFacts []facts.Envelope
			var park *backfill.PartitionLoadPark
			ownFacts, skippedByMemo, park, err = s.Backfill.LoadDeferredScopedFactsAcrossPartitionsWithPark(
				ctx, s.Backfill.DB, params, owedToLoad, nil)
			if err != nil {
				return closure, inboundStats, fmt.Errorf("load owed partition facts for closure: %w", err)
			}
			if !park.Empty() {
				if closure.parked == nil {
					closure.parked = map[backfill.ScopeGenerationPartition]struct{}{}
				}
				for _, partition := range park.Partitions {
					closure.parked[partition] = struct{}{}
				}
			}
			if len(ownFacts) > 0 {
				ownFacts, err = s.Backfill.AppendArgoCDGeneratorConfigFacts(ctx, s.Backfill.DB, catalog, ownFacts)
				if err != nil {
					return closure, inboundStats, err
				}
			}
			for _, evidence := range facts.MustRelationshipDiscoverer().DiscoverEvidence(ownFacts, catalog) {
				if evidence.SourceRepoID != "" && evidence.TargetRepoID != "" {
					sourceRepoIDs[evidence.SourceRepoID] = struct{}{}
				}
			}
		}

		// Evidence that touches an owed repository from any other partition.
		// Partitions already loaded and discovered above — plus owed repository
		// partitions whose repoID is already in sourceRepoIDs and which hold no
		// ArgoCD facts when memo-skipped — are excluded so a monorepo's own
		// self-matching rows never hydrate or exhaust InboundBudget (#12960).
		if hasAnchors && len(owedRepos) > 0 {
			excludePartitions := inboundExcludedPartitions(closure.owed, owedRepos, load, skippedByMemo)
			stats, err := s.addInboundTargetedMaintenanceSources(
				ctx, catalog, owedRepos, load, sourceRepoIDs, excludePartitions,
			)
			inboundStats.Rows += stats.Rows
			inboundStats.Bytes += stats.Bytes
			if err != nil {
				return closure, inboundStats, err
			}
		}

		ids := make([]string, 0, len(sourceRepoIDs))
		for repoID := range sourceRepoIDs {
			ids = append(ids, repoID)
		}
		sort.Strings(ids)
		affected, err := loadActiveRepositoryGenerationsForRepos(ctx, s.Backfill.DB, ids)
		if err != nil {
			return closure, inboundStats, fmt.Errorf("load affected repository generations: %w", err)
		}
		// A remote-state reader's partition is loaded like an inbound source's,
		// so its own evidence is re-derived exactly as the whole pass derives it.
		// The partition loaded is the one the index observed the read in, not the
		// reader's current active one: a reader that advanced since the index load
		// then shows two generations of one scope to the snapshot, which skips it
		// (#12701). A reader with no observed partition falls back to its active one.
		observedReaders := remoteStateReaderPartitions(remoteState, remoteStateReaders)
		for repoID := range remoteStateReaders {
			if observed := observedReaders[repoID]; len(observed) > 0 {
				for partition := range observed {
					load[partition] = struct{}{}
				}
				continue
			}
			if identity, ok := affected[repoID]; ok {
				load[backfill.ScopeGenerationPartition{ScopeID: identity.ScopeID, GenerationID: identity.GenerationID}] = struct{}{}
			}
		}

		promotedThisRound := 0
		for _, identity := range affected {
			partition := backfill.ScopeGenerationPartition{ScopeID: identity.ScopeID, GenerationID: identity.GenerationID}
			if _, owed := closure.owed[partition]; owed {
				continue
			}
			committed, err := s.PhaseCommitted(ctx, s.Backfill.DB, partition)
			if err != nil {
				return closure, inboundStats, err
			}
			if committed {
				continue
			}
			closure.owed[partition] = struct{}{}
			closure.promoted = append(closure.promoted, partition)
			promotedThisRound++
		}
		if promotedThisRound > 0 {
			continue
		}
		closure.load = load
		closure.affectedRepos = affected
		promoted := make(map[backfill.ScopeGenerationPartition]struct{}, len(closure.promoted))
		for _, partition := range closure.promoted {
			promoted[partition] = struct{}{}
		}
		closure.promoted = sortedPartitions(promoted)
		return closure, inboundStats, nil
	}
}

// inboundExcludedPartitions computes the partitions that
// addInboundTargetedMaintenanceSources can skip without altering
// (load, sourceRepoIDs) (#12960): every owed partition that was just loaded and
// discovered (not skipped by the memo gate), plus every owed repository
// partition already in load (whose repoID is already in sourceRepoIDs and which
// holds no ArgoCD generator config facts when memo-skipped). Memo-skipped
// non-repository (e.g. cloud) partitions are NOT excluded so their
// cross-repository SourceRepoIDs cannot be missed.
func inboundExcludedPartitions(
	owed map[backfill.ScopeGenerationPartition]struct{},
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
	load map[backfill.ScopeGenerationPartition]struct{},
	skippedByMemo map[backfill.ScopeGenerationPartition]struct{},
) map[backfill.ScopeGenerationPartition]struct{} {
	excluded := make(map[backfill.ScopeGenerationPartition]struct{}, len(owed))
	for partition := range owed {
		if _, skipped := skippedByMemo[partition]; !skipped {
			excluded[partition] = struct{}{}
		}
	}
	for _, identity := range owedRepos {
		partition := backfill.ScopeGenerationPartition{
			ScopeID:      identity.ScopeID,
			GenerationID: identity.GenerationID,
		}
		if _, inLoad := load[partition]; inLoad {
			excluded[partition] = struct{}{}
		}
	}
	return excluded
}

// addInboundTargetedMaintenanceSources streams the facts that can match an owed
// repository one (scope_id, generation_id) partition at a time and records
// every partition whose own evidence touches an owed repository in load, and
// the sources of that evidence in sourceRepoIDs.
//
// The load runs through backfill.StreamAnchorScopedRelationshipFactsByPartition
// so peak heap stays O(single partition) instead of buffering the entire fleet
// into one slice (#12941). s.InboundBudget guards each individual partition's
// raw payload bytes (failing loudly with ErrRelationshipFactLoadBudgetExceeded
// if a single partition exceeds it) while allowing widely-referenced shared
// repositories whose fleet-wide references exceed the single-partition budget
// to succeed. The returned stats report the total rows and bytes scanned across
// all partitions, for the pass's inbound metric.
//
// Each group's evidence is discovered from the group plus the ArgoCD config
// files its own ApplicationSets reference, because the ApplicationSet
// renders its deploy edges from those files. Evidence the config files would
// produce on their own is attributed to the group too; that can only widen the
// affected set, and a wider set still equals the whole pass on every partition
// it holds (the whole pass touches all of them).
//
// An owed external config repository needs no rule of its own: every
// ApplicationSet evidence kind targets the config repository (relationships
// appendDiscoveryEvidence and appendDeploySourceEvidence), so the control
// repository's group touches it.
func (s Store) addInboundTargetedMaintenanceSources(
	ctx context.Context,
	catalog []relationships.CatalogEntry,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
	load map[backfill.ScopeGenerationPartition]struct{},
	sourceRepoIDs map[string]struct{},
	excludePartitions map[backfill.ScopeGenerationPartition]struct{},
) (backfill.RelationshipFactLoadStats, error) {
	owedRepoIDs := make(map[string]struct{}, len(owedRepos))
	for repoID := range owedRepos {
		owedRepoIDs[repoID] = struct{}{}
	}
	stats, err := backfill.StreamAnchorScopedRelationshipFactsByPartition(
		ctx,
		s.Backfill.DB,
		backfill.RepositoryScopedCatalog(catalog, owedRepoIDs),
		s.InboundBudget,
		func(visitCtx context.Context, partition backfill.ScopeGenerationPartition, group []facts.Envelope) error {
			var configFacts []facts.Envelope
			if refs := facts.MustRelationshipDiscoverer().ResolveArgoCDGeneratorConfigRepos(group, catalog); len(refs) > 0 {
				configRepoIDs := make([]string, 0, len(refs))
				for _, ref := range refs {
					configRepoIDs = append(configRepoIDs, ref.ConfigRepoID)
				}
				var configErr error
				configFacts, configErr = backfill.LoadArgoCDGeneratorConfigFacts(visitCtx, s.Backfill.DB, configRepoIDs)
				if configErr != nil {
					return fmt.Errorf("load argocd config facts for closure group %q: %w", partition.ScopeID, configErr)
				}
			}
			groupEvidence := relationships.DedupeEvidenceFacts(
				facts.MustRelationshipDiscoverer().DiscoverEvidence(backfill.MergeRelationshipFacts(group, configFacts), catalog))
			touched := false
			for _, evidence := range groupEvidence {
				if evidence.SourceRepoID == "" || evidence.TargetRepoID == "" {
					continue
				}
				_, sourceOwed := owedRepoIDs[evidence.SourceRepoID]
				_, targetOwed := owedRepoIDs[evidence.TargetRepoID]
				if !sourceOwed && !targetOwed {
					continue
				}
				touched = true
				sourceRepoIDs[evidence.SourceRepoID] = struct{}{}
			}
			if touched {
				load[partition] = struct{}{}
			}
			return nil
		},
		backfill.WithExcludedPartitions(excludePartitions),
	)
	if err != nil {
		return stats, fmt.Errorf("load inbound facts for owed repositories: %w", err)
	}
	return stats, nil
}
