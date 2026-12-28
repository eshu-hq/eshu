// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"context"
	"log/slog"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/crossplanepath"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// CompositionTargetKey identifies one Crossplane composite resource type
// (composite_group, composite_kind) referenced by a CrossplaneComposition in a
// scope.
type CompositionTargetKey struct {
	CompositeGroup string
	CompositeKind  string
}

// CompositionTargetStore persists per-scope CrossplaneComposition target keys
// and their confirmed XRD UIDs so cross-scope XRD sweeps re-drive Composition
// scopes when their target XRD lands, moves, changes UID, or becomes ambiguous.
type CompositionTargetStore interface {
	ReplaceScopeTargets(ctx context.Context, scopeID, generationID string, targets []CompositionTargetKey) (hasNewKey bool, err error)
	UpdateConfirmedXRD(ctx context.Context, scopeID, generationID string, key CompositionTargetKey, confirmedXRDUID string) error
}

// extractCrossplaneCompositionTargetKeys returns the deduplicated, sorted
// (composite_group, composite_kind) keys referenced by active, non-excluded
// CrossplaneComposition content entities in envelopes.
func extractCrossplaneCompositionTargetKeys(envelopes []facts.Envelope) []CompositionTargetKey {
	seen := make(map[CompositionTargetKey]struct{})
	var keys []CompositionTargetKey
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindContentEntity || envelope.IsTombstone {
			continue
		}
		if crossplaneContentEntityType(envelope.Payload) != crossplaneEntityTypeComposition {
			continue
		}
		if crossplanepath.IsExcludedPath(crossplanePayloadRelativePath(envelope.Payload)) {
			continue
		}
		candidate, ok := crossplaneCompositionCandidateFromPayload(envelope.Payload)
		if !ok {
			continue
		}
		key := CompositionTargetKey{
			CompositeGroup: candidate.group,
			CompositeKind:  candidate.kind,
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Slice(keys, func(a, b int) bool {
		if keys[a].CompositeGroup != keys[b].CompositeGroup {
			return keys[a].CompositeGroup < keys[b].CompositeGroup
		}
		return keys[a].CompositeKind < keys[b].CompositeKind
	})
	return keys
}

// hasUnresolvedCompositionTargetKey reports whether at least one key in
// targetKeys produced zero IMPLEMENTS edge rows in rows.
func hasUnresolvedCompositionTargetKey(targetKeys []CompositionTargetKey, rows []map[string]any) bool {
	if len(targetKeys) == 0 {
		return false
	}
	resolved := make(map[CompositionTargetKey]struct{}, len(targetKeys))
	for _, row := range rows {
		if payloadcore.AnyToString(row["rel_type"]) != crossplaneImplementsRelType {
			continue
		}
		resolved[CompositionTargetKey{
			CompositeGroup: payloadcore.AnyToString(row["claim_group"]),
			CompositeKind:  payloadcore.AnyToString(row["claim_kind"]),
		}] = struct{}{}
	}
	for _, key := range targetKeys {
		if _, ok := resolved[key]; !ok {
			return true
		}
	}
	return false
}

// updateConfirmedCompositionTargets confirms written IMPLEMENTS edges in the
// graph and stamps each composition target key's confirmed_xrd_uid. A key gets
// a non-empty confirmed_xrd_uid only when every resolved IMPLEMENTS row for
// that key confirmed in the graph against the same XRD UID; unresolved,
// ambiguous, partially confirmed, unwired-reader, or errored keys stamp ""
// conservatively so future XRD sweeps still re-drive the scope.
func (h CrossplaneSatisfiedByMaterializationHandler) updateConfirmedCompositionTargets(
	ctx context.Context,
	targetScopeID string,
	generationID string,
	targetKeys []CompositionTargetKey,
	rows []map[string]any,
) {
	if h.CompositionTargets == nil || len(targetKeys) == 0 {
		return
	}

	implementsByKey := make(map[CompositionTargetKey][]map[string]any, len(targetKeys))
	implementsRows := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if payloadcore.AnyToString(row["rel_type"]) != crossplaneImplementsRelType {
			continue
		}
		implementsRows = append(implementsRows, row)
		key := CompositionTargetKey{
			CompositeGroup: payloadcore.AnyToString(row["claim_group"]),
			CompositeKind:  payloadcore.AnyToString(row["claim_kind"]),
		}
		implementsByKey[key] = append(implementsByKey[key], row)
	}

	confirmedPairs := make(map[string]struct{})
	if len(implementsRows) > 0 {
		confirmedRows, err := h.confirmWrittenCrossplaneImplementsEdges(ctx, targetScopeID, implementsRows)
		if err != nil {
			slog.ErrorContext(
				ctx, "crossplane implements edge existence confirmation failed",
				telemetry.EventAttr("crossplane.implements.edge_confirmation_failed"),
				log.ScopeID(targetScopeID),
				log.GenerationID(generationID),
				slog.String("error", err.Error()),
			)
		} else {
			for _, row := range confirmedRows {
				confirmedPairs[crossplaneEdgePairKey(row)] = struct{}{}
			}
		}
	}

	for _, key := range targetKeys {
		confirmedXRDUID := confirmedCompositionKeyXRDUID(implementsByKey[key], confirmedPairs)
		if err := h.CompositionTargets.UpdateConfirmedXRD(ctx, targetScopeID, generationID, key, confirmedXRDUID); err != nil {
			slog.ErrorContext(
				ctx, "crossplane composition target confirmed xrd update failed",
				telemetry.EventAttr("crossplane.composition_targets.update_confirmed_xrd_failed"),
				log.ScopeID(targetScopeID),
				log.GenerationID(generationID),
				slog.String("composite_group", key.CompositeGroup),
				slog.String("composite_kind", key.CompositeKind),
				slog.String("error", err.Error()),
			)
		}
	}
}

func confirmedCompositionKeyXRDUID(resolvedRows []map[string]any, confirmedPairs map[string]struct{}) string {
	if len(resolvedRows) == 0 {
		return ""
	}
	commonXRD := ""
	for _, row := range resolvedRows {
		xrdUID := payloadcore.AnyToString(row["xrd_uid"])
		if xrdUID == "" {
			return ""
		}
		if _, ok := confirmedPairs[crossplaneEdgePairKey(row)]; !ok {
			return ""
		}
		if commonXRD == "" {
			commonXRD = xrdUID
		} else if commonXRD != xrdUID {
			return ""
		}
	}
	return commonXRD
}
