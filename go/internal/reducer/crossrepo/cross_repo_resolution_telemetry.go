// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const crossRepoEdgeDropReasonForeignOwned = "foreign_owned"

// recordCrossRepoEdgesDropped records bounded ownership drops by relationship
// type so a broken single-writer attribution premise is visible in metrics
// without changing the established resolved-edge counter's meaning.
func (h *CrossRepoRelationshipHandler) recordCrossRepoEdgesDropped(
	ctx context.Context,
	resolved []relationships.ResolvedRelationship,
) {
	if h.Instruments == nil || len(resolved) == 0 {
		return
	}

	counts := make(map[string]int64)
	for _, relationship := range resolved {
		counts[string(relationship.RelationshipType)]++
	}
	types := make([]string, 0, len(counts))
	for relationshipType := range counts {
		types = append(types, relationshipType)
	}
	sort.Strings(types)
	for _, relationshipType := range types {
		h.Instruments.CrossRepoEdgesDropped.Add(
			ctx,
			counts[relationshipType],
			metric.WithAttributes(
				attribute.String("relationship_type", relationshipType),
				attribute.String("reason", crossRepoEdgeDropReasonForeignOwned),
			),
		)
	}
}

func (h *CrossRepoRelationshipHandler) checkBackwardEvidenceReadiness(
	ctx context.Context,
	scopeID string,
	generationID string,
	start time.Time,
) error {
	readinessLookup := h.ReadinessLookup
	readinessKey, hasReadinessKey := crossRepoBackwardEvidenceReadinessKey(scopeID, generationID)
	if hasReadinessKey && h.ReadinessPrefetch != nil {
		resolvedLookup, err := h.ReadinessPrefetch(
			ctx,
			[]gpphase.PhaseKey{readinessKey},
			gpphase.PhaseBackwardEvidenceCommitted,
		)
		if err != nil {
			return fmt.Errorf("prefetch graph projection readiness: %w", err)
		}
		readinessLookup = resolvedLookup
	}
	if hasReadinessKey && readinessLookup == nil {
		slog.WarnContext(
			ctx, "cross-repo readiness lookup not configured; bypassing backward evidence gate",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("keyspace", string(gpphase.KeyspaceCrossRepoEvidence)),
			slog.String("phase", string(gpphase.PhaseBackwardEvidenceCommitted)),
		)
	}
	if !hasReadinessKey || readinessLookup == nil {
		return nil
	}
	ready, found := readinessLookup(readinessKey, gpphase.PhaseBackwardEvidenceCommitted)
	if found && ready {
		return nil
	}
	inapplicable := false
	if h.BackwardEvidenceInapplicable != nil {
		var err error
		inapplicable, err = h.BackwardEvidenceInapplicable(ctx, scopeID, generationID)
		if err != nil {
			return fmt.Errorf("check backward evidence inapplicable state: %w", err)
		}
	}
	if inapplicable {
		slog.InfoContext(
			ctx, "cross-repo resolution bypassing backward evidence gate: activation obligation inapplicable",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("reason", "backward_evidence_inapplicable"),
		)
		return nil
	}
	slog.InfoContext(
		ctx, "cross-repo resolution gated",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.String("reason", "backward_evidence_not_committed"),
	)
	h.recordDuration(ctx, start, scopeID)
	return BackwardEvidenceNotReadyError{
		ScopeID:      scopeID,
		GenerationID: generationID,
	}
}
