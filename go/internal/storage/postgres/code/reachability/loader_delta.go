// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"context"
	"fmt"
	"log/slog"

	codeintel "github.com/eshu-hq/eshu/go/internal/contract/code/intel"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func (s *CodeReachabilityStore) observeDeltaLoad(ctx context.Context, outcome string) {
	if s.DeltaLoadObserver != nil {
		s.DeltaLoadObserver(ctx, outcome)
	}
}

func (s *CodeReachabilityStore) refuseDeltaBaseUnavailable(
	ctx context.Context,
	scopeID, repositoryID, generationID, reason string,
) {
	if s.Logger != nil {
		s.Logger.WarnContext(
			ctx,
			"code reachability delta load refused fail-closed; base lineage unavailable",
			log.ScopeID(scopeID),
			log.RepositoryID(repositoryID),
			log.GenerationID(generationID),
			slog.String("reason", reason),
		)
	}
	s.observeDeltaLoad(ctx, DeltaLoadOutcomeBaseUnavailable)
}

// loadDeltaCodeReachabilityEdges resolves an active delta generation's ordered
// lineage chain [F, D1, ..., Dk] inside one READ ONLY REPEATABLE READ snapshot,
// verifies base completeness and retention intactness, folds per-link intents
// with canonical repo-relative path normalization, and reconciles target
// liveness and callee changes against content_entities. When any lineage or
// base invariant fails, it returns (nil, false, nil) so the caller skips the
// candidate fail-closed without stamping a watermark.
func (s *CodeReachabilityStore) loadDeltaCodeReachabilityEdges(
	ctx context.Context,
	scopeID string,
	repositoryID string,
	sourceRunID string,
	generationID string,
) ([]codeintel.CodeReachabilityEdge, bool, error) {
	queryer := db.Queryer(s.database)
	var tx db.Transaction
	if beginner, ok := s.database.(db.ReadOnlyRepeatableReadBeginner); ok {
		var err error
		tx, err = beginner.BeginReadOnlyRepeatableRead(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("begin delta code reachability read transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		queryer = tx
	} else if s.Logger != nil && s.snapshotFallbackLogged.CompareAndSwap(false, true) {
		s.Logger.WarnContext(
			ctx,
			"code reachability delta load database does not support READ ONLY REPEATABLE READ snapshots; falling back to non-transactional reads",
			log.ScopeID(scopeID),
			log.RepositoryID(repositoryID),
			log.GenerationID(generationID),
		)
	}

	edges, ok, reason, err := loadDeltaCodeReachabilityEdgesInSnapshot(
		ctx, queryer, scopeID, repositoryID, sourceRunID, generationID,
	)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		s.refuseDeltaBaseUnavailable(ctx, scopeID, repositoryID, generationID, reason)
		return nil, false, nil
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("commit delta code reachability read transaction: %w", err)
		}
	}
	return edges, true, nil
}

func loadDeltaCodeReachabilityEdgesInSnapshot(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	repositoryID string,
	sourceRunID string,
	generationID string,
) ([]codeintel.CodeReachabilityEdge, bool, string, error) {
	chain, ok, reason, err := resolveDeltaReachabilityChain(ctx, queryer, scopeID, generationID)
	if err != nil || !ok {
		return nil, ok, reason, err
	}

	// Verify F has an accepted full run passing CompleteRunGateSQL, and every
	// intermediate delta Di has an accepted complete run passing
	// ReachabilityRunGateSQL.
	baseRunID, found, err := verifyDeltaBaseFullRun(ctx, queryer, scopeID, repositoryID, chain[0].generationID)
	if err != nil {
		return nil, false, "", err
	}
	if !found {
		return nil, false, "base_run_incomplete", nil
	}
	chain[0].sourceRunID = baseRunID
	chain[len(chain)-1].sourceRunID = sourceRunID

	if len(chain) > 2 {
		intermediateIDs := make([]string, 0, len(chain)-2)
		for _, link := range chain[1 : len(chain)-1] {
			intermediateIDs = append(intermediateIDs, link.generationID)
		}
		runByGen, err := verifyDeltaIntermediateRuns(ctx, queryer, scopeID, repositoryID, intermediateIDs)
		if err != nil {
			return nil, false, "", err
		}
		for i := 1; i < len(chain)-1; i++ {
			runID, ok := runByGen[chain[i].generationID]
			if !ok || runID == "" {
				return nil, false, "intermediate_delta_run_incomplete", nil
			}
			chain[i].sourceRunID = runID
		}
	}

	// Probe generation_retention_events for EVERY superseded link in
	// [F, D1, ..., D(k-1)].
	supersededIDs := make([]string, 0, len(chain)-1)
	for _, link := range chain[:len(chain)-1] {
		if link.status == "superseded" {
			supersededIDs = append(supersededIDs, link.generationID)
		}
	}
	if len(supersededIDs) > 0 {
		pruned, err := deltaChainLinksPruned(ctx, queryer, scopeID, supersededIDs)
		if err != nil {
			return nil, false, "", err
		}
		if pruned {
			return nil, false, "lineage_pruned", nil
		}
	}

	// Load repository facts for [F, D1, ..., Dk] to extract repo_path and
	// delta touched/deleted paths for D1..Dk.
	chainGenIDs := make([]string, len(chain))
	chainRunIDs := make([]string, len(chain))
	for i, link := range chain {
		chainGenIDs[i] = link.generationID
		chainRunIDs[i] = link.sourceRunID
	}
	repoFactsByGen, err := loadDeltaRepositoryFacts(ctx, queryer, scopeID, chainGenIDs)
	if err != nil {
		return nil, false, "", err
	}

	repoPathByGen := make(map[string]string, len(chain))
	allRepoPaths := make([]string, 0, len(chain))
	seenRepoPaths := make(map[string]struct{}, len(chain))
	addRepoPath := func(genID, raw string) {
		p := cleanRepoRoot(raw)
		if p == "" {
			return
		}
		repoPathByGen[genID] = p
		if _, dup := seenRepoPaths[p]; !dup {
			seenRepoPaths[p] = struct{}{}
			allRepoPaths = append(allRepoPaths, p)
		}
	}
	addRepoPath(chain[0].generationID, extractRepoPathFromEnvelopes(repoFactsByGen[chain[0].generationID]))

	deltaScopes := make([]facts.DeltaScope, len(chain)-1)
	for i := 1; i < len(chain); i++ {
		genID := chain[i].generationID
		scope := facts.ParseDeltaScope(repoFactsByGen[genID])
		if !scope.IsDelta {
			return nil, false, "delta_scope_missing", nil
		}
		addRepoPath(genID, scope.RepoPath)
		deltaScopes[i-1] = scope
	}

	// Load completed non-refresh code_calls and inheritance_edges intents for
	// every link in [F, D1, ..., Dk].
	edgesByGen, err := loadDeltaChainEdges(ctx, queryer, scopeID, repositoryID, chainGenIDs, chainRunIDs)
	if err != nil {
		return nil, false, "", err
	}

	// Normalize every link's edge paths to canonical repo-relative form.
	normalizeLinkEdges := func(genID string, raw []deltaReachabilityEdge) []deltaReachabilityEdge {
		roots := orderedRepoRoots(repoPathByGen[genID], allRepoPaths)
		out := make([]deltaReachabilityEdge, len(raw))
		for i, edge := range raw {
			edge.sourceFile = normalizeRepoRelativePath(edge.sourceFile, roots...)
			edge.calleeFile = normalizeRepoRelativePath(edge.calleeFile, roots...)
			out[i] = edge
		}
		return out
	}

	baseEdges := normalizeLinkEdges(chain[0].generationID, edgesByGen[chain[0].generationID])
	steps := make([]deltaFoldStep, len(chain)-1)
	for i := 1; i < len(chain); i++ {
		genID := chain[i].generationID
		scope := deltaScopes[i-1]
		roots := orderedRepoRoots(repoPathByGen[genID], allRepoPaths)
		steps[i-1] = deltaFoldStep{
			changed: normalizePathSet(scope.Changed, roots...),
			deleted: normalizePathSet(scope.Deleted, roots...),
			edges:   normalizeLinkEdges(genID, edgesByGen[genID]),
		}
	}

	folded := foldDeltaReachabilityChain(baseEdges, steps)
	if len(folded.edges) == 0 {
		return []codeintel.CodeReachabilityEdge{}, true, "", nil
	}

	// Single PK lookup over all surviving source and target entity IDs.
	liveEntities, err := loadLiveEntityIDs(ctx, queryer, collectUniqueEndpointEntityIDs(folded.edges))
	if err != nil {
		return nil, false, "", err
	}

	var modifiedEntities []deltaLiveEntity
	if needsCalleeReconciliation(repositoryID, folded.edges, liveEntities, folded.netDeleted) && len(folded.allModified) > 0 {
		modifiedPaths := sortedSetKeys(folded.allModified)
		modifiedEntities, err = loadModifiedFileEntities(ctx, queryer, repositoryID, modifiedPaths, allRepoPaths)
		if err != nil {
			return nil, false, "", err
		}
	}

	finalEdges := reconcileAndFinalizeDeltaEdges(
		repositoryID, folded.edges, liveEntities, folded.netDeleted, folded.allModified, modifiedEntities,
	)
	return finalEdges, true, "", nil
}

func resolveDeltaReachabilityChain(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	generationID string,
) ([]deltaChainLink, bool, string, error) {
	target, found, err := loadDeltaTargetGeneration(ctx, queryer, scopeID, generationID)
	if err != nil {
		return nil, false, "", err
	}
	if !found || !target.isDelta || !target.activatedAt.Valid {
		return nil, false, "target_generation_not_activated_delta", nil
	}
	if !target.stillActive {
		return nil, false, "target_generation_superseded", nil
	}

	baseline := target.deltaBaselineCommitSHA
	unionBase := target.deltaUnionBaseCommitSHA
	if unionBase == "" && baseline != "" {
		unionBase = baseline
	}

	if unionBase != "" {
		if !target.deltaIncremental {
			base, found, err := loadSingleDeltaChainLink(ctx, queryer, deltaReachabilityLegacyFullBaseSQL, scopeID, unionBase)
			if err != nil {
				return nil, false, "", err
			}
			if !found {
				return nil, false, "base_full_missing", nil
			}
			return []deltaChainLink{
				base,
				{
					generationID:    target.generationID,
					status:          target.status,
					isDelta:         true,
					sourceCommitSHA: target.sourceCommitSHA,
					activatedAt:     target.activatedAt.Time,
				},
			}, true, "", nil
		}

		chain, err := loadDeltaChainLinks(
			ctx, queryer, deltaReachabilityFencedChainSQL,
			scopeID, target.generationID, unionBase, maxDeltaReachabilityChainLinks,
		)
		if err != nil {
			return nil, false, "", err
		}
		if len(chain) < 2 || len(chain) > maxDeltaReachabilityChainLinks {
			return nil, false, "fenced_chain_broken_or_over_depth", nil
		}
		if chain[0].isDelta || chain[0].sourceCommitSHA != unionBase {
			return nil, false, "fenced_chain_missing_full_root", nil
		}
		if chain[len(chain)-1].generationID != target.generationID {
			return nil, false, "fenced_chain_target_mismatch", nil
		}
		for _, link := range chain[1:] {
			if !link.isDelta {
				return nil, false, "fenced_chain_non_delta_member", nil
			}
		}
		return chain, true, "", nil
	}

	if !target.deltaIncremental {
		return nil, false, "unfenced_non_incremental_delta", nil
	}

	base, found, err := loadSingleDeltaChainLink(
		ctx, queryer, deltaReachabilityUnfencedBaseSQL,
		scopeID, target.activatedAt.Time, target.generationID,
	)
	if err != nil {
		return nil, false, "", err
	}
	if !found {
		return nil, false, "unfenced_base_full_missing", nil
	}
	deltas, err := loadDeltaChainLinks(
		ctx, queryer, deltaReachabilityUnfencedDeltasSQL,
		scopeID, base.activatedAt, base.generationID,
		target.activatedAt.Time, target.generationID, maxDeltaReachabilityChainLinks,
	)
	if err != nil {
		return nil, false, "", err
	}
	if len(deltas) == 0 || len(deltas) > maxDeltaReachabilityChainDepth {
		return nil, false, "unfenced_chain_empty_or_over_depth", nil
	}
	if deltas[len(deltas)-1].generationID != target.generationID {
		return nil, false, "unfenced_chain_target_mismatch", nil
	}
	chain := make([]deltaChainLink, 0, 1+len(deltas))
	chain = append(chain, base)
	chain = append(chain, deltas...)
	return chain, true, "", nil
}
