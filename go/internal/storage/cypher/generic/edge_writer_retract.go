// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func validateEdgeRetractTypes(edgeTypes []string) ([]string, error) {
	if len(edgeTypes) == 0 {
		return nil, fmt.Errorf("edge retract requires at least one registered edge type")
	}
	seen := make(map[string]struct{}, len(edgeTypes))
	out := make([]string, 0, len(edgeTypes))
	for _, et := range edgeTypes {
		if err := ValidateEdgeType(et); err != nil {
			return nil, err
		}
		if _, dup := seen[et]; dup {
			continue
		}
		seen[et] = struct{}{}
		out = append(out, et)
	}
	return out, nil
}

// EdgeRetractCypher validates spec and returns the canonical scope-fenced
// Cypher edge retract template GenericEdgeWriter.RetractEdges executes for it.
func EdgeRetractCypher(spec EdgeRetractSpec) (string, error) {
	if err := ValidateLabel(spec.SourceLabel); err != nil {
		return "", fmt.Errorf("generic edge retract source: %w", err)
	}
	if err := ValidateLabel(spec.TargetLabel); err != nil {
		return "", fmt.Errorf("generic edge retract target: %w", err)
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return "", fmt.Errorf("generic edge retract: %w", err)
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return "", err
	}
	return buildEdgeRetractCypher(spec.SourceLabel, spec.TargetLabel, edgeTypes, rulePack, spec.AdoptLegacyUnpackedOwner), nil
}

func buildEdgeRetractCypher(sourceLabel, targetLabel string, edgeTypes []string, rulePack string, adoptLegacy bool) string {
	var b strings.Builder
	b.WriteString("MATCH (source:")
	b.WriteString(sourceLabel)
	b.WriteString(")-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(:")
	b.WriteString(targetLabel)
	b.WriteString(")\nWHERE rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("rel", adoptLegacy))
	}
	b.WriteString("\nDELETE rel")
	return b.String()
}

// RetractEdges removes edges of spec.EdgeTypes between spec.SourceLabel and
// spec.TargetLabel fenced by rel.scope_id IN $scope_ids and
// rel.evidence_source = $evidence_source (plus optional rel.rule_pack). It
// deletes relationships only, never endpoint nodes, and always dispatches
// sequentially via Execute.
func (w *GenericEdgeWriter) RetractEdges(ctx context.Context, spec EdgeRetractSpec) error {
	if len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateLabel(spec.SourceLabel); err != nil {
		return fmt.Errorf("generic edge retract source: %w", err)
	}
	if err := ValidateLabel(spec.TargetLabel); err != nil {
		return fmt.Errorf("generic edge retract target: %w", err)
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	cypher := buildEdgeRetractCypher(spec.SourceLabel, spec.TargetLabel, edgeTypes, rulePack, spec.AdoptLegacyUnpackedOwner)

	params := map[string]any{
		"scope_ids":                                  slices.Clone(spec.ScopeIDs),
		"evidence_source":                            evidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phase,
		sourcecypher.StatementMetadataEntityLabelKey: strings.Join(edgeTypes, "|"),
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"edge=%s retract scopes=%d generation=%s",
			strings.Join(edgeTypes, "|"),
			len(spec.ScopeIDs),
			strings.TrimSpace(spec.GenerationID),
		),
	}
	if rulePack != "" {
		params["rule_pack"] = rulePack
	}

	stmt := sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}
	return dispatchRetract(ctx, w.executor, []sourcecypher.Statement{stmt})
}

// RetractEdgesBySourceIDs removes scope- and writer-owned edges anchored on
// indexed source node identities (`WHERE source.<key> IN $source_ids`),
// avoiding full-label scans on large graphs. Always dispatches sequentially
// via Execute, never ExecuteGroup.
func (w *GenericEdgeWriter) RetractEdgesBySourceIDs(
	ctx context.Context,
	spec EdgeRetractSpec,
	sourceIDs []string,
) error {
	if len(sourceIDs) == 0 || len(spec.ScopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, []string{spec.SourceIdentityKey}); err != nil {
		return fmt.Errorf("generic edge retract by source ids: %w", err)
	}
	if spec.TargetLabel != "" {
		if err := ValidateLabel(spec.TargetLabel); err != nil {
			return fmt.Errorf("generic edge retract by source ids target: %w", err)
		}
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge retract by source ids: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge retract by source ids requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	var b strings.Builder
	b.WriteString("MATCH (source:")
	b.WriteString(spec.SourceLabel)
	b.WriteString(")-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(")
	if spec.TargetLabel != "" {
		b.WriteString(":")
		b.WriteString(spec.TargetLabel)
	}
	b.WriteString(")\nWHERE source.")
	b.WriteString(spec.SourceIdentityKey)
	b.WriteString(" IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("rel", spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nDELETE rel")
	cypher := b.String()

	typeTag := strings.Join(edgeTypes, "|")
	batches := sourcecypher.ChunkStrings(sourceIDs, w.batchSize)
	stmts := make([]sourcecypher.Statement, 0, len(batches))
	for _, batch := range batches {
		params := map[string]any{
			"source_ids":                           batch,
			"scope_ids":                            slices.Clone(spec.ScopeIDs),
			"evidence_source":                      evidenceSource,
			sourcecypher.StatementMetadataPhaseKey: phase,
			sourcecypher.StatementMetadataEntityLabelKey: typeTag,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract_by_ids scopes=%d ids=%d",
				typeTag,
				len(spec.ScopeIDs),
				len(batch),
			),
		}
		if rulePack != "" {
			params["rule_pack"] = rulePack
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     cypher,
			Parameters: params,
		})
	}
	return dispatchRetract(ctx, w.executor, stmts)
}

func validateRelationshipIdentityKeys(keys []string, edgeType string) ([]string, map[string]struct{}, error) {
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, rk := range keys {
		if err := ValidatePropertyName(rk); err != nil {
			return nil, nil, fmt.Errorf("relationship identity key: %w", err)
		}
		if isProvenanceProperty(rk) {
			return nil, nil, fmt.Errorf("relationship identity key %q is a standardized provenance key", rk)
		}
		if _, dup := seen[rk]; dup {
			return nil, nil, fmt.Errorf("duplicate relationship identity key %q for edge type %q", rk, edgeType)
		}
		seen[rk] = struct{}{}
		out = append(out, rk)
	}
	return out, seen, nil
}

// EdgeRepoRetractSpec declares a repository-anchored edge retract for
// GenericEdgeWriter.RetractEdgesByRepoIDs and RetractEdgesByTargetRepoPaths.
type EdgeRepoRetractSpec struct {
	SourceLabel              string
	SourceIdentityKey        string
	TargetLabel              string
	TargetPathProperty       string
	EdgeTypes                []string
	EvidenceSource           string
	RulePack                 string
	AdoptLegacyUnpackedOwner bool
	GenerationID             string
	Phase                    string
}

// RetractEdgesByRepoIDs deletes edges of spec.EdgeTypes anchored on
// `source.<SourceIdentityKey> IN $repo_ids` and fenced by `rel.evidence_source`
// (plus optional `rel.rule_pack`), without requiring `rel.scope_id` so both
// migrated Tier-2 edges and pre-migration Tier-1 repo-keyed edges retract
// cleanly. Always dispatches sequentially through Execute.
func (w *GenericEdgeWriter) RetractEdgesByRepoIDs(
	ctx context.Context,
	spec EdgeRepoRetractSpec,
	repoIDs []string,
) error {
	if len(repoIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, []string{spec.SourceIdentityKey}); err != nil {
		return fmt.Errorf("generic edge repo retract source: %w", err)
	}
	if spec.TargetLabel != "" {
		if err := ValidateLabel(spec.TargetLabel); err != nil {
			return fmt.Errorf("generic edge repo retract target: %w", err)
		}
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge repo retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge repo retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	var b strings.Builder
	b.WriteString("MATCH (source:")
	b.WriteString(spec.SourceLabel)
	b.WriteString(")-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(")
	if spec.TargetLabel != "" {
		b.WriteString(":")
		b.WriteString(spec.TargetLabel)
	}
	b.WriteString(")\nWHERE source.")
	b.WriteString(spec.SourceIdentityKey)
	b.WriteString(" IN $repo_ids\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("rel", spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nDELETE rel")

	sortedRepos := slices.Clone(repoIDs)
	sort.Strings(sortedRepos)
	sortedRepos = slices.Compact(sortedRepos)
	typeTag := strings.Join(edgeTypes, "|")
	batches := sourcecypher.ChunkStrings(sortedRepos, w.batchSize)
	stmts := make([]sourcecypher.Statement, 0, len(batches))
	for _, batch := range batches {
		params := map[string]any{
			"repo_ids":                                   batch,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       phase,
			sourcecypher.StatementMetadataEntityLabelKey: typeTag,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract_by_repo repos=%d generation=%s",
				typeTag,
				len(batch),
				strings.TrimSpace(spec.GenerationID),
			),
		}
		if rulePack != "" {
			params["rule_pack"] = rulePack
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     b.String(),
			Parameters: params,
		})
	}
	return dispatchRetract(ctx, w.executor, stmts)
}

// RetractEdgesByTargetRepoPaths deletes edges of spec.EdgeTypes whose source
// matches `source.<SourceIdentityKey> = row.repo_id` and whose target carries
// `target.<TargetPathProperty> IN row.paths`, fenced by `rel.evidence_source`
// (plus optional `rel.rule_pack`). Always dispatches sequentially through
// Execute (never ExecuteGroup).
func (w *GenericEdgeWriter) RetractEdgesByTargetRepoPaths(
	ctx context.Context,
	spec EdgeRepoRetractSpec,
	pathsByRepoID map[string][]string,
) error {
	scopes := repoPathScopes(pathsByRepoID)
	if len(scopes) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic edge writer executor is required")
	}
	if err := ValidateIdentityKeys(spec.SourceLabel, []string{spec.SourceIdentityKey}); err != nil {
		return fmt.Errorf("generic edge repo path retract source: %w", err)
	}
	if err := ValidateLabel(spec.TargetLabel); err != nil {
		return fmt.Errorf("generic edge repo path retract target: %w", err)
	}
	if err := ValidatePropertyName(spec.TargetPathProperty); err != nil {
		return fmt.Errorf("generic edge repo path retract target_path_property: %w", err)
	}
	edgeTypes, err := validateEdgeRetractTypes(spec.EdgeTypes)
	if err != nil {
		return fmt.Errorf("generic edge repo path retract: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic edge repo path retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultEdgeWritePhase
	}

	var b strings.Builder
	b.WriteString("UNWIND $scopes AS row\nMATCH (source:")
	b.WriteString(spec.SourceLabel)
	b.WriteString(" {")
	b.WriteString(spec.SourceIdentityKey)
	b.WriteString(": row.repo_id})-[rel:")
	b.WriteString(strings.Join(edgeTypes, "|"))
	b.WriteString("]->(target:")
	b.WriteString(spec.TargetLabel)
	b.WriteString(")\nWHERE target.")
	b.WriteString(spec.TargetPathProperty)
	b.WriteString(" IN row.paths\n  AND rel.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("rel", spec.AdoptLegacyUnpackedOwner))
	}
	b.WriteString("\nDELETE rel")

	typeTag := strings.Join(edgeTypes, "|")
	params := map[string]any{
		"scopes":                               scopes,
		"evidence_source":                      evidenceSource,
		sourcecypher.StatementMetadataPhaseKey: phase,
		sourcecypher.StatementMetadataEntityLabelKey: typeTag,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"edge=%s retract_by_repo_path repos=%d generation=%s",
			typeTag,
			len(scopes),
			strings.TrimSpace(spec.GenerationID),
		),
	}
	if rulePack != "" {
		params["rule_pack"] = rulePack
	}

	stmt := sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     b.String(),
		Parameters: params,
	}
	return dispatchRetract(ctx, w.executor, []sourcecypher.Statement{stmt})
}
