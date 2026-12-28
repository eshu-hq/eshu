// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// listActiveCrossplaneCompositionCandidateFactsQuery loads one scope's active
// CrossplaneComposition content_entity facts for the Composition -> XRD
// IMPLEMENTS join (#13461). Kept strictly separate from
// listActiveCrossplaneClaimCandidateFactsQuery so the K8sResource claim query
// continues to match partial index fact_records_active_k8s_claim_redrive_idx.
// No selective payload-partial index serves this text: #12922 bars new
// payload indexes on fact_records, so the read rides the existing
// scope-generation indexes on their (scope_id, generation_id) prefix and
// (observed_at, fact_id) keyset order under a custom plan
// (crossplaneClaimQueryExecMode), heap-filtering the scope's generation for
// composition rows (TestCrossplaneCompositionReadsRideTheKeysetIndexLive).
const listActiveCrossplaneCompositionCandidateFactsQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.scope_id = $1
  AND fact.domain_family = 'code'
  AND fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND (
    fact.payload->>'entity_type' = 'CrossplaneComposition'
    OR fact.payload->>'entity_kind' = 'CrossplaneComposition'
  )
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    $2::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($2::timestamptz, $3::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// listCrossplaneCompositionOverlay reads scopeID's active CrossplaneComposition
// candidates plus, when scopeID itself is delta-active with a baseline, the
// candidates of its base the delta did not override, delete, or touch (#13461).
func (snapshot *deltaOverlaySnapshot) listCrossplaneCompositionOverlay(ctx context.Context, scopeID string) ([]facts.Envelope, error) {
	reader := snapshot.store
	sink := reader.crossplaneDeltaOverlayTelemetry(crossplaneSatisfiedByReadComposition)
	baseQuery, err := deriveDeltaOverlayBaseQuery(listActiveCrossplaneCompositionCandidateFactsQuery, crossplaneCompositionDeltaOverlayScopeParam)
	if err != nil {
		return nil, err
	}
	execMode := []any{crossplaneClaimQueryExecMode}
	scopeArgs := []any{scopeID}
	active, err := reader.listCrossplaneFactPages(ctx, "list active crossplane composition facts", listActiveCrossplaneCompositionCandidateFactsQuery, execMode, scopeArgs)
	if err != nil {
		return nil, err
	}
	targets, err := snapshot.deltaTargets(ctx)
	if err != nil {
		reader.recordDeltaOverlayFailure(ctx, sink)
		return nil, err
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(target deltaOverlayTarget) bool {
		return target.scopeID != scopeID
	})
	var base []facts.Envelope
	if baseGenerations, scan := deltaOverlayBaseGenerations(targets); scan {
		base, err = reader.listCrossplaneFactPages(ctx, "list delta base crossplane composition facts", baseQuery, execMode, scopeArgs, baseGenerations)
		if err != nil {
			reader.recordDeltaOverlayFailure(ctx, sink)
			return nil, err
		}
	}
	loaded, refusals, err := reader.overlayDeltaBaseWithRefusals(ctx, sink, targets, active, base)
	if err != nil {
		return nil, err
	}
	if err := crossplaneDeltaOverlayRefusal(crossplaneSatisfiedByReadComposition, refusals); err != nil {
		return nil, err
	}
	return loaded, nil
}
