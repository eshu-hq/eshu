// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// CrossRepoEvidenceSource is the evidence_source the cross-repo resolver stamps
// on every edge it writes, including the repo_dependency family's RUNS_ON edges.
//
// Exported because the Ifá assert gate partitions on it: workload materialization
// writes the identical (WorkloadInstance)-[:RUNS_ON]->(Platform) shape stamped
// EvidenceSourceWorkloads, so relationship type and endpoint labels cannot tell
// the two families' edges apart. The gate reads this constant rather than a
// copied literal so the assertion cannot drift from what the writer stamps.
const CrossRepoEvidenceSource = "resolver/cross-repo"

// CrossRepoBackwardEvidenceNotReadyFailureClass classifies a deferral of
// cross-repo resolution while backward evidence has not committed.
//
// Registered as a non-counting reducer retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/reducer_queue_readiness_sql.go): the scope is
// waiting on upstream evidence, not failing on its own merits. Returning
// success here instead would terminally strand the scope: the queue item
// succeeds, nothing retries it, and downstream consumers (deployable-unit
// correlation, workload materialization) read the generation's partial-or-absent
// resolved set forever (#6184).
const CrossRepoBackwardEvidenceNotReadyFailureClass = "cross_repo_backward_evidence_not_ready"

// BackwardEvidenceNotReadyError defers resolution until backward evidence
// commits. Retryable so the queue re-runs the scope instead of succeeding
// deferred. Carries the cycle's first deferral timestamp in FailureDetails so
// subsequent claims enforce BackwardEvidenceMaxWait (#12876).
type BackwardEvidenceNotReadyError struct {
	ScopeID         string
	GenerationID    string
	firstDeferredAt time.Time
	cycleStartedAt  time.Time
}

// Error describes the missing backward-evidence phase for the scope generation.
func (e BackwardEvidenceNotReadyError) Error() string {
	return fmt.Sprintf(
		"backward evidence not committed for scope %s generation %s; deferring cross-repo resolution rather than succeeding deferred",
		e.ScopeID,
		e.GenerationID,
	)
}

// Retryable reports that the bounded deferral must re-enter the durable queue.
func (BackwardEvidenceNotReadyError) Retryable() bool { return true }

// FailureClass returns the enrolled non-counting readiness class.
func (BackwardEvidenceNotReadyError) FailureClass() string {
	return CrossRepoBackwardEvidenceNotReadyFailureClass
}

// FailureDetails renders the durable deferral marker so the next claim keeps
// measuring the backward-evidence wait from the cycle's first deferral (#12876).
func (e BackwardEvidenceNotReadyError) FailureDetails() string {
	if e.firstDeferredAt.IsZero() {
		return e.Error()
	}
	return formatBackwardEvidenceDeferralDetails(e.Error(), e.firstDeferredAt, e.cycleStartedAt)
}

// EvidenceFactLoader loads persisted evidence facts for a generation.
type EvidenceFactLoader interface {
	ListEvidenceFacts(ctx context.Context, generationID string) ([]relationships.EvidenceFact, error)
}

// AssertionLoader loads relationship assertions.
type AssertionLoader interface {
	ListAssertions(ctx context.Context, relationshipType *relationships.RelationshipType) ([]relationships.Assertion, error)
}

// RepoDependencyIntentWriter persists durable repo-dependency projection
// intents plus their authoritative acceptance rows. The resolver writes
// through ReplaceRepoDependencyGenerationIntents (#12724), which makes a
// same-generation rerun authoritative; see RepoDependencyGenerationReplace.
type RepoDependencyIntentWriter interface {
	UpsertIntents(ctx context.Context, rows []sharedintent.Row) error
	ReplaceRepoDependencyGenerationIntents(ctx context.Context, req RepoDependencyGenerationReplace) (RepoDependencyGenerationReplaceResult, error)
}

// BackwardEvidenceInapplicableLookup reports whether the exact scope
// generation's activation obligation has terminally retired as inapplicable
// (for example, a repo_id collision loser or a generation without a repository
// fact). Consulted only when backward_evidence_committed is absent so an
// inapplicable generation unblocks cleanly instead of deferring forever.
type BackwardEvidenceInapplicableLookup func(ctx context.Context, scopeID, generationID string) (bool, error)

// CrossRepoRelationshipHandler resolves cross-repository relationships from
// persisted evidence facts and emits durable repo-dependency projection intents.
//
// The handler runs as part of the deployment_mapping reducer domain. It:
//  1. Loads evidence facts persisted during ingestion
//  2. Loads assertions from the assertion store
//  3. Runs relationships.Resolve() to produce candidates and resolved edges
//  4. Persists candidates and resolved edges for audit trail
//  5. Emits repo-owned shared-projection intents for later canonical writes,
//     attributed to the scope that owns each edge's source repository so the
//     same logical edge is never stamped by two generations (see
//     partitionResolvedOwnership). Activation (step 6) is unaffected: a scope
//     whose emits are all foreign still publishes its generation.
type CrossRepoRelationshipHandler struct {
	EvidenceLoader EvidenceFactLoader
	Assertions     AssertionLoader
	Persister      ResolutionPersister
	// CorrelationWake is the optional #8294 completion-driven wake. Nil
	// disables it; production wires the RelationshipStore.
	CorrelationWake              DeployableUnitCorrelationWaker
	IntentWriter                 RepoDependencyIntentWriter
	ReadinessLookup              gpphase.ReadinessLookup
	ReadinessPrefetch            gpphase.ReadinessPrefetch
	BackwardEvidenceInapplicable BackwardEvidenceInapplicableLookup
	ScopeRepos                   ScopeRepositoryReader
	Tracer                       trace.Tracer
	Instruments                  *telemetry.Instruments
	// BackwardEvidenceMaxWait bounds how long one repair cycle defers on
	// missing backward_evidence_committed before escalating to the counting
	// CrossRepoBackwardEvidenceStaleFailureClass (#12876). Non-positive values
	// default to DefaultBackwardEvidenceMaxWait (60 minutes).
	BackwardEvidenceMaxWait time.Duration
	// Now supplies the wall clock for bounded deferral caps (#11875, #12876).
	// Nil uses time.Now; tests pin it.
	Now func() time.Time
}

func (h *CrossRepoRelationshipHandler) resolve(
	ctx context.Context,
	scopeID string,
	generationID string,
	claim *resolutionClaim,
) (writes int, digest string, err error) {
	if h.EvidenceLoader == nil || h.IntentWriter == nil {
		return 0, "", nil
	}

	start := time.Now()

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanCrossRepoResolution,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, scopeID),
				attribute.String(telemetry.LogKeyGenerationID, generationID),
			),
		)
		defer span.End()
	}

	slog.InfoContext(
		ctx, "cross-repo relationship resolution started",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		log.Domain("cross_repo_resolution"),
	)

	if err := h.checkBackwardEvidenceReadiness(ctx, scopeID, generationID, start, claim); err != nil {
		return 0, "", err
	}

	// Step 1: Load persisted evidence facts.
	evidenceFacts, err := h.EvidenceLoader.ListEvidenceFacts(ctx, generationID)
	if err != nil {
		return 0, "", fmt.Errorf("load evidence facts for resolution: %w", err)
	}
	if len(evidenceFacts) == 0 {
		// Empty-evidence tombstone path. The retract intents that denormalize the
		// (now-empty) generation MUST commit before the generation is activated,
		// so a publish can never precede durable graph acceptance. See the main
		// path (steps 4-6) for the same fence rationale.
		retractRows := buildResolvedEdgeRetractionIntentRows(
			scopeID,
			nil,
			nil,
			crossRepoContributionSourceRunID(scopeID),
			generationID,
			time.Now().UTC(),
		)
		replaced, err := h.replaceGenerationIntents(ctx, scopeID, generationID, claim, retractRows, nil, nil, nil)
		if err != nil {
			return 0, "", fmt.Errorf("upsert cross-repo dependency retract intents: %w", err)
		}
		if h.Persister != nil {
			if err := h.activateResolutionGeneration(ctx, generationID, scopeID, claim); err != nil {
				return 0, "", fmt.Errorf("activate empty resolution generation: %w", err)
			}
		}
		emptyWake := ResolvedUpsertResult{RepoIDs: replaced.PrunedRepoIDs}
		if err := h.wakeActivatedResolutionCorrelations(ctx, scopeID, generationID, emptyWake, claim); err != nil {
			return 0, "", err
		}
		// A retract row the replace synthesized for a pruned unit is a write
		// too: downstream replay keys on writes > 0 and the digest.
		emptyWrites := len(retractRows) + synthesizedRetractCount(retractRows, replaced.ReopenedRetractUnits)
		if emptyWrites == 0 {
			slog.InfoContext(
				ctx, "cross-repo resolution skipped: no evidence",
				log.ScopeID(scopeID),
				log.GenerationID(generationID),
			)
			h.recordDuration(ctx, start, scopeID)
			return 0, "", nil
		}
		slog.InfoContext(
			ctx, "cross-repo resolution emitted retract intents: no evidence",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.Int("intent_count", emptyWrites),
		)
		h.recordDuration(ctx, start, scopeID)
		return emptyWrites, resolvedSetDigest(generationID, nil), nil
	}

	evidenceFacts = relationships.DedupeEvidenceFacts(evidenceFacts)

	if h.Instruments != nil {
		h.Instruments.CrossRepoEvidenceLoaded.Add(
			ctx, int64(len(evidenceFacts)),
		)
	}

	// Step 2: Load assertions.
	var assertions []relationships.Assertion
	if h.Assertions != nil {
		assertions, err = h.Assertions.ListAssertions(ctx, nil)
		if err != nil {
			return 0, "", fmt.Errorf("load assertions for resolution: %w", err)
		}
	}

	// Step 3: Resolve.
	candidates, resolved := relationships.Resolve(
		evidenceFacts,
		assertions,
		relationships.DefaultConfidenceThreshold,
	)
	candidates = normalizeRelationshipCandidates(candidates)
	resolved = normalizeResolvedRelationships(resolved)

	// Ownership partition (single-writer per edge): keep only the resolved
	// edges sourced in this scope's own repositories, and scope the
	// retraction inputs the same way. See partitionResolvedOwnership.
	ownRepos, enforceOwnership, err := h.resolveOwnership(ctx, scopeID, generationID)
	if err != nil {
		return 0, "", fmt.Errorf("list scope repositories for resolution ownership: %w", err)
	}
	ownedResolved, droppedResolved := partitionResolvedOwnership(resolved, ownRepos, enforceOwnership)
	ownEvidenceFacts := filterEvidenceFactsBySourceRepos(evidenceFacts, ownRepos, enforceOwnership)
	if len(droppedResolved) > 0 {
		h.recordCrossRepoEdgesDropped(ctx, droppedResolved)
		slog.InfoContext(
			ctx, "cross-repo resolution dropped foreign-owned edges",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.Int("dropped", len(droppedResolved)),
			slog.Int("owned", len(ownedResolved)),
		)
	}

	slog.InfoContext(
		ctx, "cross-repo relationship resolution completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("evidence_count", len(evidenceFacts)),
		slog.Int("candidate_count", len(candidates)),
		slog.Int("resolved_count", len(resolved)),
	)

	// Steps 4 and 5: persist the resolution audit trail (candidates + resolved
	// rows) and convert resolved relationships to durable repo-dependency
	// intents, all in the writer's one replace transaction, and commit them
	// BEFORE activation (#12724). The replace is fenced on the reducer claim,
	// so an expired or taken-over execution writes none of them: it can
	// neither resurrect a retracted edge nor prune a successor's rows.
	// Candidates and resolved rows only become queryable once the generation
	// is activated (step 6). The repo-owned projection runner
	// reconstructs the full active snapshot for each source repository before
	// touching canonical graph edges. Committing acceptance first fences the
	// publish: if this write fails, the generation stays un-activated, so the
	// retry/reconciler path converges without stranding denormalized edges.
	sourceRunID := crossRepoContributionSourceRunID(scopeID)
	now := time.Now().UTC()
	retractRows := buildResolvedEdgeRetractionIntentRows(
		scopeID,
		ownEvidenceFacts,
		ownedResolved,
		sourceRunID,
		generationID,
		now,
	)
	writeRows, routeCounts := buildResolvedEdgeIntentRows(
		ownedResolved,
		scopeID,
		sourceRunID,
		generationID,
		now,
	)
	intentRows := append(retractRows, writeRows...)
	replaced, err := h.replaceGenerationIntents(ctx, scopeID, generationID, claim, retractRows, writeRows, ownedResolved, candidates)
	if err != nil {
		return 0, "", fmt.Errorf("upsert cross-repo dependency intents: %w", err)
	}
	upsertResult := replaced.Resolved
	upsertResult.RepoIDs = append(upsertResult.RepoIDs, replaced.PrunedRepoIDs...)

	// Step 6: Activate (publish) the generation now that its graph-acceptance
	// intents are durably committed. This ordering is the publish fence.
	if h.Persister != nil {
		if err := h.activateResolutionGeneration(ctx, generationID, scopeID, claim); err != nil {
			return 0, "", fmt.Errorf("activate resolution generation: %w", err)
		}
	}

	// Step 7: Completion-driven wake (#8294 / #11942 Stage 2B): run after
	// activation commits over the union of newly persisted and prior
	// active/superseded repository IDs so consumers never observe the
	// pre-activation generation and retracted target repositories reopen too.
	if err := h.wakeActivatedResolutionCorrelations(ctx, scopeID, generationID, upsertResult, claim); err != nil {
		return 0, "", err
	}

	writes = len(intentRows) + synthesizedRetractCount(retractRows, replaced.ReopenedRetractUnits)
	if writes == 0 {
		h.recordDuration(ctx, start, scopeID)
		return 0, "", nil
	}

	if h.Instruments != nil {
		for relationshipType, count := range routeCounts {
			h.Instruments.CrossRepoEdgesResolved.Add(
				ctx, int64(count),
				metric.WithAttributes(
					attribute.String("relationship_type", relationshipType),
				),
			)
		}
	}

	slog.InfoContext(
		ctx, "cross-repo relationship routing completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Any("relationship_route_counts", routeCounts),
		slog.Int("intent_count", writes),
		slog.Int("retract_intent_count", len(retractRows)),
	)

	h.recordDuration(ctx, start, scopeID)

	return writes, resolvedSetDigest(generationID, ownedResolved), nil
}

func normalizeRelationshipCandidates(candidates []relationships.Candidate) []relationships.Candidate {
	if len(candidates) == 0 {
		return nil
	}

	normalized := make([]relationships.Candidate, len(candidates))
	for i, candidate := range candidates {
		candidate.SourceRepoID = normalizeReducerRepositoryID(candidate.SourceRepoID)
		candidate.TargetRepoID = normalizeReducerRepositoryID(candidate.TargetRepoID)
		normalized[i] = candidate
	}
	return normalized
}

func normalizeResolvedRelationships(
	resolved []relationships.ResolvedRelationship,
) []relationships.ResolvedRelationship {
	if len(resolved) == 0 {
		return nil
	}

	normalized := make([]relationships.ResolvedRelationship, len(resolved))
	for i, relationship := range resolved {
		relationship.SourceRepoID = normalizeReducerRepositoryID(relationship.SourceRepoID)
		relationship.TargetRepoID = normalizeReducerRepositoryID(relationship.TargetRepoID)
		normalized[i] = relationship
	}
	return normalized
}

func normalizeReducerRepositoryID(value string) string {
	value = strings.TrimSpace(value)
	if idx := strings.Index(value, "repository:"); idx > 0 {
		prefix := value[:idx]
		if strings.HasSuffix(prefix, "scope:") {
			return value[idx:]
		}
	}
	return value
}

func crossRepoBackwardEvidenceReadinessKey(
	scopeID string,
	generationID string,
) (gpphase.PhaseKey, bool) {
	key := gpphase.PhaseKey{
		ScopeID:          strings.TrimSpace(scopeID),
		AcceptanceUnitID: strings.TrimSpace(scopeID),
		SourceRunID:      strings.TrimSpace(generationID),
		GenerationID:     strings.TrimSpace(generationID),
		Keyspace:         gpphase.KeyspaceCrossRepoEvidence,
	}
	if err := key.Validate(); err != nil {
		return gpphase.PhaseKey{}, false
	}
	return key, true
}

// recordDuration records the cross-repo resolution duration metric.
func (h *CrossRepoRelationshipHandler) recordDuration(ctx context.Context, start time.Time, scopeID string) {
	if h.Instruments != nil {
		h.Instruments.CrossRepoResolutionDuration.Record(
			ctx,
			time.Since(start).Seconds(),
		)
	}
}

// recordActivationFenced emits the operator-facing signal that a generation's
// activation was withheld because its durable graph-acceptance intents failed
// to commit. The generation is therefore left un-published so no stranded
// denormalized edges (confidence/generation_id/resolved_id) leak to the
// repo-dependency surface; the reducer retry path converges idempotently and
// the #3559/#3616 reconciler remains as defense-in-depth. The warn log gives an
// at-3-AM operator the scope, generation, withheld intent count, and failure
// class without needing a dashboard.
func (h *CrossRepoRelationshipHandler) recordActivationFenced(
	ctx context.Context,
	scopeID string,
	generationID string,
	intentCount int,
	cause error,
) {
	slog.WarnContext(
		ctx, "cross-repo activation fenced: graph acceptance not durable",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("withheld_intent_count", intentCount),
		slog.String("reason", "graph_acceptance_commit_failed"),
		slog.Any("error", cause),
	)
	if h.Instruments != nil {
		h.Instruments.CrossRepoActivationFenced.Add(
			ctx, 1,
		)
	}
}

func crossRepoContributionSourceRunID(scopeID string) string {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return "repo_dependency"
	}
	return "repo_dependency:" + scopeID
}
