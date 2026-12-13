// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func buildResolvedEdgeRetractionIntentRows(
	scopeID string,
	evidenceFacts []relationships.EvidenceFact,
	resolved []relationships.ResolvedRelationship,
	sourceRunID string,
	generationID string,
	createdAt time.Time,
) []sharedintent.Row {
	sourceRepoIDs := retractionSourceRepoIDs(scopeID, evidenceFacts)
	if len(sourceRepoIDs) == 0 {
		return nil
	}

	resolvedSources := make(map[string]struct{}, len(resolved))
	for _, relationship := range resolved {
		repoID := normalizeReducerRepositoryID(relationship.SourceRepoID)
		if repoID == "" {
			continue
		}
		resolvedSources[repoID] = struct{}{}
	}

	rows := make([]sharedintent.Row, 0, len(sourceRepoIDs))
	for _, repoID := range sourceRepoIDs {
		if _, ok := resolvedSources[repoID]; ok {
			continue
		}
		rows = append(rows, buildResolvedEdgeRetractionIntentRow(
			repoID,
			scopeID,
			sourceRunID,
			generationID,
			createdAt,
		))
	}
	return rows
}

func buildResolvedEdgeRetractionIntentRow(
	repoID string,
	scopeID string,
	sourceRunID string,
	generationID string,
	createdAt time.Time,
) sharedintent.Row {
	payload := map[string]any{
		"repo_id":         repoID,
		"action":          "retract",
		"evidence_source": CrossRepoEvidenceSource,
		"generation_id":   generationID,
	}

	return sharedintent.Build(sharedintent.Input{
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     fmt.Sprintf("retract:repo:%s", repoID),
		ScopeID:          scopeID,
		AcceptanceUnitID: repoID,
		RepositoryID:     repoID,
		SourceRunID:      strings.TrimSpace(sourceRunID),
		GenerationID:     generationID,
		Payload:          payload,
		CreatedAt:        createdAt,
	})
}

func retractionSourceRepoIDs(
	scopeID string,
	evidenceFacts []relationships.EvidenceFact,
) []string {
	seen := make(map[string]struct{})
	for _, fact := range evidenceFacts {
		repoID := normalizeReducerRepositoryID(fact.SourceRepoID)
		if repoID == "" {
			continue
		}
		seen[repoID] = struct{}{}
	}
	if len(seen) == 0 {
		if repoID := repoIDFromRelationshipScope(scopeID); repoID != "" {
			seen[repoID] = struct{}{}
		}
	}

	repoIDs := make([]string, 0, len(seen))
	for repoID := range seen {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)
	return repoIDs
}

func repoIDFromRelationshipScope(scopeID string) string {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return ""
	}
	if strings.HasPrefix(scopeID, scope.GitRepositoryScopePrefix) {
		return normalizeReducerRepositoryID(scopeID)
	}
	if strings.HasPrefix(scopeID, "repository:") {
		return scopeID
	}
	return ""
}

// RepoDependencyGenerationReplace is one resolution's authoritative write of
// its generation (#12724). A same-generation rerun can shrink the resolved
// set: evidence the deferred backfill retracted (a terraform_remote_state
// owner that dropped, moved, or made ambiguous a key) leaves no edge behind.
// Before this seam the shrink stuck: resolved and candidate rows are
// insert-only, the removed edge's completed write intent stayed in the
// accepted generation's snapshot, and the upsert never reopens a completed
// row, so no projection cycle ran and the graph kept the edge.
//
// The writer applies the replace in one transaction. It deletes this
// generation's repo_dependency intents (same scope and source run) that are in
// neither Rows nor RetractRows, and the resolved and candidate rows outside
// Resolved and Candidates. It upserts Rows, and for every acceptance unit that
// lost a row it reopens that unit's retract row (RetractRow), recording the
// pruned rows' source and target repositories on it. The projection runner
// then retracts the unit's edges and rewrites only the kept rows. A rerun over
// an unchanged set prunes nothing and reopens nothing.
type RepoDependencyGenerationReplace struct {
	ScopeID      string
	GenerationID string
	SourceRunID  string
	// Rows are the write intents this resolution emits for the generation.
	Rows []sharedintent.Row
	// RetractRows are the generation's retract intents, one per source
	// repository that resolved to no edge. The writer never prunes them.
	RetractRows []sharedintent.Row
	// Resolved and Candidates are the rows this resolution persisted; every
	// other row of the generation is pruned.
	Resolved   []relationships.ResolvedRelationship
	Candidates []relationships.Candidate
	// RetractRow builds the generation's retract intent for one acceptance
	// unit (source repository).
	RetractRow func(acceptanceUnitID string) sharedintent.Row
	// Claim, when set, fences the whole replace on the exact reducer claim
	// that computed it: the writer locks the claimant deployment_mapping
	// work row after its advisory locks and before any write, and returns
	// reducercontract.ErrExecutionClaimRejected, writing nothing, once that
	// claim has expired or been taken over. Nil leaves the replace unfenced.
	Claim *RepoDependencyReplaceClaim
}

// RepoDependencyReplaceClaim names the reducer claim a replace is fenced on:
// the claimant work item and the last_attempt_at its claim stamped, the same
// pair ActivateResolutionGenerationForClaim checks.
type RepoDependencyReplaceClaim struct {
	WorkItemID string
	ClaimedAt  time.Time
}

// RepoDependencyGenerationReplaceResult reports what a replace took back.
type RepoDependencyGenerationReplaceResult struct {
	PrunedIntents    int64
	PrunedResolved   int64
	PrunedCandidates int64
	// ReopenedRetractUnits are the acceptance units whose retract row this
	// replace reopened.
	ReopenedRetractUnits []string
	// PrunedRepoIDs is every repository, source or target, that a replace of
	// this generation ever took a row from, read back from the generation's retract rows, so
	// a rerun after a crash between the replace and the completion wake still
	// wakes them.
	PrunedRepoIDs []string
	// Resolved reports what the replace's resolved-row insert wrote. The
	// writer persists Candidates and Resolved inside the replace transaction,
	// so a fenced (rejected) replace writes neither.
	Resolved ResolvedUpsertResult
}

// Bounded kind labels for eshu_dp_relationship_generation_retractions_total
// recorded by the resolver.
const (
	retractionKindIntentsPruned    = "intents_pruned"
	retractionKindResolvedPruned   = "resolved_pruned"
	retractionKindCandidatesPruned = "candidates_pruned"
	retractionKindRetractReopened  = "retract_reopened"
)

// replaceGenerationIntents runs the writer's same-generation replace and
// records what it pruned. A failure fences activation like a failed upsert.
func (h *CrossRepoRelationshipHandler) replaceGenerationIntents(
	ctx context.Context,
	scopeID, generationID string,
	claim *resolutionClaim,
	retractRows, writeRows []sharedintent.Row,
	resolved []relationships.ResolvedRelationship,
	candidates []relationships.Candidate,
) (RepoDependencyGenerationReplaceResult, error) {
	sourceRunID := crossRepoContributionSourceRunID(scopeID)
	createdAt := h.now()
	req := RepoDependencyGenerationReplace{
		ScopeID: scopeID, GenerationID: generationID, SourceRunID: sourceRunID,
		Rows: writeRows, RetractRows: retractRows, Resolved: resolved, Candidates: candidates,
		RetractRow: func(acceptanceUnitID string) sharedintent.Row {
			return buildResolvedEdgeRetractionIntentRow(acceptanceUnitID, scopeID, sourceRunID, generationID, createdAt)
		},
	}
	if claim != nil {
		req.Claim = &RepoDependencyReplaceClaim{WorkItemID: claim.workItemID, ClaimedAt: claim.claimedAt}
	}
	result, err := h.IntentWriter.ReplaceRepoDependencyGenerationIntents(ctx, req)
	if errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		// The claim moved on (expiry or takeover): the replace wrote nothing
		// and the claim's current holder owns the generation. This is a fence
		// working, not a graph-acceptance commit failure.
		slog.WarnContext(
			ctx, "cross-repo replace fenced: reducer claim no longer held",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.Int("withheld_intent_count", len(retractRows)+len(writeRows)),
			slog.String("reason", "execution_claim_rejected"),
		)
		return result, err
	}
	if err != nil {
		h.recordActivationFenced(ctx, scopeID, generationID, len(retractRows)+len(writeRows), err)
		return result, err
	}
	if h.Instruments != nil && h.Instruments.RelationshipGenerationRetractions != nil {
		for kind, n := range map[string]int64{
			retractionKindIntentsPruned:    result.PrunedIntents,
			retractionKindResolvedPruned:   result.PrunedResolved,
			retractionKindCandidatesPruned: result.PrunedCandidates,
			retractionKindRetractReopened:  int64(len(result.ReopenedRetractUnits)),
		} {
			if n > 0 {
				h.Instruments.RelationshipGenerationRetractions.Add(ctx, n, metric.WithAttributes(telemetry.AttrKind(kind)))
			}
		}
	}
	if result.PrunedIntents > 0 || result.PrunedResolved > 0 || result.PrunedCandidates > 0 {
		slog.InfoContext(
			ctx, "cross-repo resolution pruned same-generation rows",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.Int64("pruned_intents", result.PrunedIntents),
			slog.Int64("pruned_resolved", result.PrunedResolved),
			slog.Int64("pruned_candidates", result.PrunedCandidates),
			slog.Any("reopened_retract_units", result.ReopenedRetractUnits),
			slog.Any("pruned_repo_ids", result.PrunedRepoIDs),
		)
	}
	return result, nil
}

// synthesizedRetractCount counts the reopened retract units the replace wrote
// beyond the generation's own retract rows: units that lost a write row and
// had their retract row built by RetractRow.
func synthesizedRetractCount(retractRows []sharedintent.Row, reopened []string) int {
	own := make(map[string]struct{}, len(retractRows))
	for _, row := range retractRows {
		own[row.AcceptanceUnitID] = struct{}{}
	}
	n := 0
	for _, unit := range reopened {
		if _, ok := own[unit]; !ok {
			n++
		}
	}
	return n
}
