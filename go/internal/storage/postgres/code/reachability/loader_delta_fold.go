// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/codeintel"
)

type deltaReachabilityEdge struct {
	sourceEntityID   string
	targetEntityID   string
	relationshipType string
	resolutionMethod string
	sourceFile       string
	calleeFile       string
	calleeSymbol     string
	calleeEntityType string
	fullName         string
}

type deltaFoldStep struct {
	changed map[string]struct{}
	deleted map[string]struct{}
	edges   []deltaReachabilityEdge
}

type deltaFoldResult struct {
	edges       []deltaReachabilityEdge
	netDeleted  map[string]struct{}
	allModified map[string]struct{}
}

type deltaLiveEntity struct {
	entityID     string
	relativePath string
	entityName   string
	entityType   string
	scipSymbol   string
}

func cleanRepoRoot(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == "/" {
		return ""
	}
	return strings.TrimSuffix(cleaned, "/")
}

func orderedRepoRoots(preferred string, all []string) []string {
	roots := make([]string, 0, len(all)+1)
	seen := make(map[string]struct{}, len(all)+1)
	if p := cleanRepoRoot(preferred); p != "" {
		roots = append(roots, p)
		seen[p] = struct{}{}
	}
	rest := make([]string, 0, len(all))
	for _, r := range all {
		p := cleanRepoRoot(r)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		rest = append(rest, p)
	}
	sort.Slice(rest, func(i, j int) bool {
		if len(rest[i]) != len(rest[j]) {
			return len(rest[i]) > len(rest[j])
		}
		return rest[i] < rest[j]
	})
	return append(roots, rest...)
}

// normalizeRepoRelativePath canonicalizes raw to a slash-separated
// repo-relative path by stripping any matching repoPath prefix.
func normalizeRepoRelativePath(raw string, repoPaths ...string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		return ""
	}
	for _, repoPath := range repoPaths {
		root := cleanRepoRoot(repoPath)
		if root == "" {
			continue
		}
		if cleaned == root {
			return ""
		}
		if rel, ok := strings.CutPrefix(cleaned, root+"/"); ok {
			cleaned = path.Clean(rel)
			break
		}
	}
	for strings.HasPrefix(cleaned, "./") {
		cleaned = strings.TrimPrefix(cleaned, "./")
	}
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func normalizePathSet(paths []string, repoPaths ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if norm := normalizeRepoRelativePath(p, repoPaths...); norm != "" {
			out[norm] = struct{}{}
		}
	}
	return out
}

func extractRepoPathFromEnvelopes(envelopes []facts.Envelope) string {
	for _, env := range envelopes {
		if strings.TrimSuffix(env.FactKind, "Fact") != "repository" {
			continue
		}
		if p, ok := env.Payload["path"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
		if p, ok := env.Payload["local_path"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

// foldDeltaReachabilityChain starts from base full generation F's edges and
// applies each delta step Di in order: retracting prior edges whose normalized
// source file is in Di's changed or deleted paths, then merging Di's edges.
func foldDeltaReachabilityChain(
	baseEdges []deltaReachabilityEdge,
	steps []deltaFoldStep,
) deltaFoldResult {
	active := make([]deltaReachabilityEdge, len(baseEdges))
	copy(active, baseEdges)

	netDeleted := make(map[string]struct{})
	allModified := make(map[string]struct{})

	for _, step := range steps {
		for p := range step.deleted {
			netDeleted[p] = struct{}{}
		}
		for p := range step.changed {
			delete(netDeleted, p)
			allModified[p] = struct{}{}
		}
		if len(step.changed) > 0 || len(step.deleted) > 0 {
			kept := active[:0]
			for _, edge := range active {
				if edge.sourceFile != "" {
					if _, changed := step.changed[edge.sourceFile]; changed {
						continue
					}
					if _, deleted := step.deleted[edge.sourceFile]; deleted {
						continue
					}
				}
				kept = append(kept, edge)
			}
			active = kept
		}
		active = append(active, step.edges...)
	}

	for p := range netDeleted {
		delete(allModified, p)
	}
	return deltaFoldResult{
		edges:       active,
		netDeleted:  netDeleted,
		allModified: allModified,
	}
}

func collectUniqueTargetEntityIDs(edges []deltaReachabilityEdge) []string {
	seen := make(map[string]struct{}, len(edges))
	ids := make([]string, 0, len(edges))
	for _, edge := range edges {
		if edge.targetEntityID == "" {
			continue
		}
		if _, ok := seen[edge.targetEntityID]; ok {
			continue
		}
		seen[edge.targetEntityID] = struct{}{}
		ids = append(ids, edge.targetEntityID)
	}
	return ids
}

func needsCalleeReconciliation(
	edges []deltaReachabilityEdge,
	liveTargets map[string]struct{},
	netDeleted map[string]struct{},
) bool {
	for _, edge := range edges {
		if _, live := liveTargets[edge.targetEntityID]; live {
			continue
		}
		if edge.calleeFile != "" {
			if _, deleted := netDeleted[edge.calleeFile]; deleted {
				continue
			}
		}
		return true
	}
	return false
}

func sortedSetKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// reconcileAndFinalizeDeltaEdges drops stale or deleted targets, unambiguously
// rebinds moved callees in modified files, deduplicates by
// (source_entity_id, target_entity_id, relationship_type), and sorts
// deterministically.
func reconcileAndFinalizeDeltaEdges(
	edges []deltaReachabilityEdge,
	liveTargets map[string]struct{},
	netDeleted map[string]struct{},
	allModified map[string]struct{},
	modifiedEntities []deltaLiveEntity,
) []codeintel.CodeReachabilityEdge {
	bySCIP := make(map[string][]deltaLiveEntity, len(modifiedEntities))
	byFile := make(map[string][]deltaLiveEntity, len(allModified))
	for _, ent := range modifiedEntities {
		if ent.scipSymbol != "" {
			bySCIP[ent.scipSymbol] = append(bySCIP[ent.scipSymbol], ent)
		}
		if ent.relativePath != "" {
			byFile[ent.relativePath] = append(byFile[ent.relativePath], ent)
		}
	}

	type edgeKey struct {
		source string
		target string
		rel    string
	}
	bestByKey := make(map[edgeKey]codeintel.CodeReachabilityEdge, len(edges))

	for _, edge := range edges {
		targetID := edge.targetEntityID
		if _, live := liveTargets[targetID]; !live {
			if edge.calleeFile != "" {
				if _, deleted := netDeleted[edge.calleeFile]; deleted {
					continue
				}
			}
			rebound, ok := rebindMissingCalleeTarget(edge, allModified, bySCIP, byFile)
			if !ok {
				continue
			}
			targetID = rebound
		}

		candidate := codeintel.CodeReachabilityEdge{
			SourceEntityID:   edge.sourceEntityID,
			TargetEntityID:   targetID,
			RelationshipType: edge.relationshipType,
			ResolutionMethod: edge.resolutionMethod,
		}
		key := edgeKey{
			source: candidate.SourceEntityID,
			target: candidate.TargetEntityID,
			rel:    candidate.RelationshipType,
		}
		if existing, exists := bestByKey[key]; !exists || strongerDeltaEdgeMethod(candidate.ResolutionMethod, existing.ResolutionMethod) {
			bestByKey[key] = candidate
		}
	}

	result := make([]codeintel.CodeReachabilityEdge, 0, len(bestByKey))
	for _, edge := range bestByKey {
		result = append(result, edge)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].SourceEntityID != result[j].SourceEntityID {
			return result[i].SourceEntityID < result[j].SourceEntityID
		}
		if result[i].TargetEntityID != result[j].TargetEntityID {
			return result[i].TargetEntityID < result[j].TargetEntityID
		}
		return result[i].RelationshipType < result[j].RelationshipType
	})
	return result
}

func rebindMissingCalleeTarget(
	edge deltaReachabilityEdge,
	allModified map[string]struct{},
	bySCIP map[string][]deltaLiveEntity,
	byFile map[string][]deltaLiveEntity,
) (string, bool) {
	if edge.calleeSymbol != "" {
		matches := bySCIP[edge.calleeSymbol]
		if len(matches) == 1 {
			return matches[0].entityID, true
		}
		if len(matches) > 1 {
			return "", false
		}
	}
	if edge.calleeFile == "" || edge.fullName == "" {
		return "", false
	}
	if _, modified := allModified[edge.calleeFile]; !modified {
		return "", false
	}
	candidates := byFile[edge.calleeFile]
	if len(candidates) == 0 {
		return "", false
	}
	if id, matched, ambiguous := matchUniqueEntityInFile(candidates, edge.fullName, edge.calleeEntityType); ambiguous {
		return "", false
	} else if matched {
		return id, true
	}
	if shortName := trailingEntityName(edge.fullName); shortName != "" && shortName != edge.fullName {
		if id, matched, ambiguous := matchUniqueEntityInFile(candidates, shortName, edge.calleeEntityType); !ambiguous && matched {
			return id, true
		}
	}
	return "", false
}

func matchUniqueEntityInFile(
	candidates []deltaLiveEntity,
	name string,
	entityType string,
) (entityID string, matched bool, ambiguous bool) {
	for _, ent := range candidates {
		if ent.entityName != name {
			continue
		}
		if entityType != "" && !strings.EqualFold(ent.entityType, entityType) {
			continue
		}
		if matched {
			return "", false, true
		}
		entityID = ent.entityID
		matched = true
	}
	return entityID, matched, false
}

func trailingEntityName(fullName string) string {
	s := strings.TrimSpace(fullName)
	if s == "" {
		return ""
	}
	for _, sep := range []string{"->", "::", "."} {
		if idx := strings.LastIndex(s, sep); idx >= 0 {
			s = s[idx+len(sep):]
		}
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "()")
	return strings.TrimSpace(s)
}

func strongerDeltaEdgeMethod(candidate, existing string) bool {
	c := codeprovenance.Confidence(candidate)
	e := codeprovenance.Confidence(existing)
	if c != e {
		return c > e
	}
	return candidate < existing
}
