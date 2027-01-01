// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"fmt"
	"slices"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// EdgePairRetractSpec declares an exact-pair edge retract for
// GenericEdgeWriter.RetractEdgesByPairs. Each row names one (source, target)
// endpoint pair; only a relationship of EdgeType between exactly that pair is
// removed, so a sibling edge from the same source to another target is never
// touched.
type EdgePairRetractSpec struct {
	// SourceLabel and TargetLabel must satisfy graph.IsRegisteredLabel.
	SourceLabel string
	TargetLabel string
	// SourceIdentityKeys and TargetIdentityKeys must each match one complete
	// identity key group for their label. Rows carry the values under
	// "source_<key>" and "target_<key>".
	SourceIdentityKeys []string
	TargetIdentityKeys []string
	// EdgeType must satisfy edgetype.IsRegistered.
	EdgeType string
	// ScopeIDs and EvidenceSource are required so a retract never deletes a
	// foreign-scope or foreign-writer edge.
	ScopeIDs       []string
	EvidenceSource string
	// RulePack optionally adds the rule_pack ownership fence.
	RulePack string
	// AdoptLegacyUnpackedOwner widens the RulePack fence as in EdgeRetractSpec.
	AdoptLegacyUnpackedOwner bool
	// GenerationID is recorded in statement metadata diagnostics.
	GenerationID string
	// Phase optionally overrides StatementMetadataPhaseKey for diagnostics.
	Phase string
}

// RetractEdgesByPairs deletes the relationship of spec.EdgeType between each
// named (source, target) pair, fenced by rel.scope_id IN $scope_ids and
// rel.evidence_source = $evidence_source (plus the optional rule_pack fence).
// It deletes relationships only, never endpoint nodes, and dispatches
// sequentially through Execute. Retrying a batch is safe: a pair whose edge is
// already gone matches nothing.
func (w *GenericEdgeWriter) RetractEdgesByPairs(
	ctx context.Context,
	spec EdgePairRetractSpec,
	pairs []map[string]any,
) error {
	if len(pairs) == 0 || len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, spec.SourceIdentityKeys); err != nil {
		return fmt.Errorf("generic edge pair retract source: %w", err)
	}
	if err := ValidateIdentityKeys(spec.TargetLabel, spec.TargetIdentityKeys); err != nil {
		return fmt.Errorf("generic edge pair retract target: %w", err)
	}
	if err := ValidateEdgeType(spec.EdgeType); err != nil {
		return fmt.Errorf("generic edge pair retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge pair retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(pairs))
	for i, pair := range pairs {
		row := make(map[string]any, len(spec.SourceIdentityKeys)+len(spec.TargetIdentityKeys))
		for _, key := range spec.SourceIdentityKeys {
			val, err := validateNonEmptyIdentityValue(pair, "source_"+key, i, "generic edge pair retract", spec.SourceLabel)
			if err != nil {
				return err
			}
			row["source_"+key] = val
		}
		for _, key := range spec.TargetIdentityKeys {
			val, err := validateNonEmptyIdentityValue(pair, "target_"+key, i, "generic edge pair retract", spec.TargetLabel)
			if err != nil {
				return err
			}
			row["target_"+key] = val
		}
		rows = append(rows, row)
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	stmts := sourcecypher.BuildBatchedStatements(buildEdgePairRetractCypher(spec, rulePack), rows, w.batchSize)
	for i := range stmts {
		batchRows := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Operation = sourcecypher.OperationCanonicalRetract
		stmts[i].Parameters["scope_ids"] = slices.Clone(spec.ScopeIDs)
		stmts[i].Parameters["evidence_source"] = evidenceSource
		if rulePack != "" {
			stmts[i].Parameters["rule_pack"] = rulePack
		}
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = spec.EdgeType
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s retract_by_pairs scopes=%d pairs=%d generation=%s",
			spec.EdgeType, len(spec.ScopeIDs), len(batchRows), strings.TrimSpace(spec.GenerationID),
		)
	}
	return dispatchRetract(ctx, w.executor, stmts)
}

func buildEdgePairRetractCypher(spec EdgePairRetractSpec, rulePack string) string {
	var b strings.Builder
	b.WriteString("UNWIND $rows AS row\nMATCH (source:")
	b.WriteString(spec.SourceLabel)
	writePairAnchor(&b, spec.SourceIdentityKeys, "source_")
	b.WriteString(")-[rel:")
	b.WriteString(spec.EdgeType)
	b.WriteString("]->(target:")
	b.WriteString(spec.TargetLabel)
	writePairAnchor(&b, spec.TargetIdentityKeys, "target_")
	b.WriteString(")\nWHERE rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("rel", spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nDELETE rel")
	return b.String()
}

func writePairAnchor(b *strings.Builder, keys []string, rowPrefix string) {
	b.WriteString(" {")
	for i, key := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteString(": row.")
		b.WriteString(rowPrefix)
		b.WriteString(key)
	}
	b.WriteString("}")
}
