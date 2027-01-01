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

// NodeRepoRetractSpec declares a repository-anchored node retract for
// GenericNodeWriter.RetractNodesByRepoIDs and RetractNodesByRepoPaths.
type NodeRepoRetractSpec struct {
	Label                    string
	RepoProperty             string
	PathProperty             string
	EvidenceSource           string
	RulePack                 string
	AdoptLegacyUnpackedOwner bool
	OrphanOnly               bool
	GenerationID             string
	Phase                    string
}

// RetractNodesByRepoIDs deletes all nodes of spec.Label owned by
// spec.EvidenceSource whose spec.RepoProperty is in repoIDs. Always dispatches
// sequentially through Execute (never ExecuteGroup).
func (w *GenericNodeWriter) RetractNodesByRepoIDs(
	ctx context.Context,
	spec NodeRepoRetractSpec,
	repoIDs []string,
) error {
	if len(repoIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node writer executor is required")
	}
	if err := ValidateLabel(spec.Label); err != nil {
		return fmt.Errorf("generic node repo retract: %w", err)
	}
	if err := ValidatePropertyName(spec.RepoProperty); err != nil {
		return fmt.Errorf("generic node repo retract repo_property: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic node repo retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodeWritePhase
	}

	var b strings.Builder
	b.WriteString("MATCH (n:")
	b.WriteString(spec.Label)
	b.WriteString(")\nWHERE n.")
	b.WriteString(spec.RepoProperty)
	b.WriteString(" IN $repo_ids\n  AND n.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("n", spec.AdoptLegacyUnpackedOwner))
	}
	if spec.OrphanOnly {
		b.WriteString("\n  AND NOT EXISTS { (n)--() }\nDELETE n")
	} else {
		b.WriteString("\nDETACH DELETE n")
	}

	sortedRepos := slices.Clone(repoIDs)
	sort.Strings(sortedRepos)
	sortedRepos = slices.Compact(sortedRepos)
	params := map[string]any{
		"repo_ids":                                   sortedRepos,
		"evidence_source":                            evidenceSource,
		sourcecypher.StatementMetadataPhaseKey:       phase,
		sourcecypher.StatementMetadataEntityLabelKey: spec.Label,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"label=%s retract_by_repo repos=%d generation=%s",
			spec.Label,
			len(sortedRepos),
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

// RetractNodesByRepoPaths deletes nodes of spec.Label owned by
// spec.EvidenceSource whose (spec.RepoProperty, spec.PathProperty) match one
// of the per-repository path lists in pathsByRepoID, preventing cross-repo
// over-retraction when multiple repositories share identical relative paths.
// Always dispatches sequentially through Execute (never ExecuteGroup).
func (w *GenericNodeWriter) RetractNodesByRepoPaths(
	ctx context.Context,
	spec NodeRepoRetractSpec,
	pathsByRepoID map[string][]string,
) error {
	scopes := repoPathScopes(pathsByRepoID)
	if len(scopes) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("generic node writer executor is required")
	}
	if err := ValidateLabel(spec.Label); err != nil {
		return fmt.Errorf("generic node repo path retract: %w", err)
	}
	if err := ValidatePropertyName(spec.RepoProperty); err != nil {
		return fmt.Errorf("generic node repo path retract repo_property: %w", err)
	}
	if err := ValidatePropertyName(spec.PathProperty); err != nil {
		return fmt.Errorf("generic node repo path retract path_property: %w", err)
	}
	evidenceSource := strings.TrimSpace(spec.EvidenceSource)
	if evidenceSource == "" {
		return fmt.Errorf("generic node repo path retract requires non-empty evidence_source")
	}
	rulePack := strings.TrimSpace(spec.RulePack)
	if err := requireAdoptRulePack(spec.AdoptLegacyUnpackedOwner, rulePack); err != nil {
		return err
	}
	phase := strings.TrimSpace(spec.Phase)
	if phase == "" {
		phase = defaultNodeWritePhase
	}

	var b strings.Builder
	b.WriteString("UNWIND $scopes AS row\nMATCH (n:")
	b.WriteString(spec.Label)
	b.WriteString(")\nWHERE n.")
	b.WriteString(spec.RepoProperty)
	b.WriteString(" = row.repo_id\n  AND n.")
	b.WriteString(spec.PathProperty)
	b.WriteString(" IN row.paths\n  AND n.evidence_source = $evidence_source")
	if rulePack != "" {
		b.WriteString("\n  AND ")
		b.WriteString(rulePackRetractClause("n", spec.AdoptLegacyUnpackedOwner))
	}
	if spec.OrphanOnly {
		b.WriteString("\n  AND NOT EXISTS { (n)--() }\nDELETE n")
	} else {
		b.WriteString("\nDETACH DELETE n")
	}

	params := map[string]any{
		"scopes":                               scopes,
		"evidence_source":                      evidenceSource,
		sourcecypher.StatementMetadataPhaseKey: phase,
		sourcecypher.StatementMetadataEntityLabelKey: spec.Label,
		sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
			"label=%s retract_by_repo_path repos=%d generation=%s",
			spec.Label,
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

func repoPathScopes(pathsByRepoID map[string][]string) []map[string]any {
	repoIDs := make([]string, 0, len(pathsByRepoID))
	for repoID, paths := range pathsByRepoID {
		if strings.TrimSpace(repoID) == "" || len(paths) == 0 {
			continue
		}
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)
	scopes := make([]map[string]any, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		seen := make(map[string]struct{}, len(pathsByRepoID[repoID]))
		clean := make([]string, 0, len(pathsByRepoID[repoID]))
		for _, p := range pathsByRepoID[repoID] {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			clean = append(clean, p)
		}
		if len(clean) == 0 {
			continue
		}
		sort.Strings(clean)
		scopes = append(scopes, map[string]any{"repo_id": repoID, "paths": clean})
	}
	return scopes
}
