// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"sort"
	"strings"
	"time"
)

// assembleEcosystemDependencyGraph is the pure assembly step: it attaches
// each repository's deduplicated, deterministically sorted outgoing edges
// and dependencies, folds in any loaded summary, and derives org. It is
// kept free of backend reads so the 350-repo assembly cost is benchmarkable.
func assembleEcosystemDependencyGraph(
	repos []ecosystemRepoRow,
	edges []ecosystemEdgeRow,
	summaries map[string]RepositoryContentCoverage,
	includeSummaries bool,
	scope string,
	truncated bool,
	now time.Time,
) ecosystemDependencyGraphResponse {
	included := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		included[repo.ID] = struct{}{}
	}
	edgesBySource := make(map[string][]ecosystemEdgeRow)
	seenEdges := make(map[string]struct{})
	for _, edge := range edges {
		if _, ok := included[edge.SourceID]; !ok {
			continue
		}
		if edge.Verb == "SATISFIED_BY" && edge.SourceTool == "" {
			edge.SourceTool = "crossplane"
		}
		key := edge.SourceID + "\x00" + edge.TargetID + "\x00" + edge.Verb + "\x00" + edge.SourceTool
		if _, dup := seenEdges[key]; dup {
			continue
		}
		seenEdges[key] = struct{}{}
		edgesBySource[edge.SourceID] = append(edgesBySource[edge.SourceID], edge)
	}

	repositories := make([]ecosystemDependencyGraphRepository, 0, len(repos))
	for _, repo := range repos {
		entry := ecosystemDependencyGraphRepository{
			ID:           repo.ID,
			Name:         repo.Name,
			RepoSlug:     repo.RepoSlug,
			Dependencies: make([]string, 0),
			Edges:        make([]ecosystemDependencyGraphEdge, 0),
		}
		sourceEdges := edgesBySource[repo.ID]
		sort.Slice(sourceEdges, func(i, j int) bool {
			left, right := ecosystemEdgeTargetName(sourceEdges[i]), ecosystemEdgeTargetName(sourceEdges[j])
			if left != right {
				return left < right
			}
			if sourceEdges[i].Verb != sourceEdges[j].Verb {
				return sourceEdges[i].Verb < sourceEdges[j].Verb
			}
			if sourceEdges[i].SourceTool != sourceEdges[j].SourceTool {
				return sourceEdges[i].SourceTool < sourceEdges[j].SourceTool
			}
			return sourceEdges[i].TargetID < sourceEdges[j].TargetID
		})
		seenDependencies := make(map[string]struct{})
		for _, edge := range sourceEdges {
			target := ecosystemEdgeTargetName(edge)
			entry.Edges = append(entry.Edges, ecosystemDependencyGraphEdge{
				Target:     target,
				TargetID:   edge.TargetID,
				Verb:       edge.Verb,
				SourceTool: edge.SourceTool,
			})
			if _, dup := seenDependencies[target]; !dup {
				seenDependencies[target] = struct{}{}
				entry.Dependencies = append(entry.Dependencies, target)
			}
		}
		sort.Strings(entry.Dependencies)
		if includeSummaries {
			if coverage, ok := summaries[repo.ID]; ok && coverage.Available {
				entry.FileCount = intPointer(coverage.FileCount)
				entry.EntityCount = intPointer(coverage.EntityCount)
				entry.Languages = ecosystemSummaryLanguages(coverage)
				entry.EntityTypes = ecosystemSummaryEntityTypes(coverage)
			}
		}
		repositories = append(repositories, entry)
	}

	return ecosystemDependencyGraphResponse{
		Org:          ecosystemDependencyGraphOrg(repos),
		GeneratedAt:  now.Format(time.RFC3339),
		Scope:        scope,
		TotalRepos:   len(repositories),
		Truncated:    truncated,
		Repositories: repositories,
	}
}

func ecosystemEdgeTargetName(edge ecosystemEdgeRow) string {
	if edge.TargetName != "" {
		return edge.TargetName
	}
	if edge.TargetSlug != "" {
		if idx := strings.LastIndex(edge.TargetSlug, "/"); idx >= 0 && idx+1 < len(edge.TargetSlug) {
			return edge.TargetSlug[idx+1:]
		}
		return edge.TargetSlug
	}
	return edge.TargetID
}

// ecosystemDependencyGraphOrg derives the shared owner prefix when every
// returned repository carries the same non-empty owner in its slug.
func ecosystemDependencyGraphOrg(repos []ecosystemRepoRow) string {
	if len(repos) == 0 {
		return ""
	}
	org := ""
	for _, repo := range repos {
		owner, _, found := strings.Cut(repo.RepoSlug, "/")
		if !found || owner == "" {
			return ""
		}
		if org == "" {
			org = owner
			continue
		}
		if owner != org {
			return ""
		}
	}
	return org
}

func ecosystemSummaryLanguages(coverage RepositoryContentCoverage) []string {
	seen := make(map[string]struct{}, len(coverage.Languages))
	languages := make([]string, 0, len(coverage.Languages))
	for _, language := range coverage.Languages {
		if language.Language == "" {
			continue
		}
		if _, dup := seen[language.Language]; dup {
			continue
		}
		seen[language.Language] = struct{}{}
		languages = append(languages, language.Language)
	}
	sort.Strings(languages)
	return languages
}

// ecosystemSummaryEntityTypes returns the top entity types by count,
// descending, tie-broken alphabetically, capped at the response limit.
func ecosystemSummaryEntityTypes(coverage RepositoryContentCoverage) []string {
	counts := make([]RepositoryEntityTypeCount, 0, len(coverage.EntityTypes))
	for _, entityType := range coverage.EntityTypes {
		if entityType.EntityType == "" {
			continue
		}
		counts = append(counts, entityType)
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].Count != counts[j].Count {
			return counts[i].Count > counts[j].Count
		}
		return counts[i].EntityType < counts[j].EntityType
	})
	if len(counts) > ecosystemDependencyGraphEntityTypeLimit {
		counts = counts[:ecosystemDependencyGraphEntityTypeLimit]
	}
	names := make([]string, 0, len(counts))
	for _, entityType := range counts {
		names = append(names, entityType.EntityType)
	}
	return names
}

func intPointer(value int) *int {
	return &value
}

// EcosystemSummariesFromContent adapts the wired content store to the batch
// summary port when it implements one (the Postgres content reader does).
// A store without the batch read leaves summaries unloaded rather than
// falling back to per-repository reads.
func EcosystemSummariesFromContent(content ContentStore) EcosystemRepositorySummaryStore {
	if content == nil {
		return nil
	}
	store, _ := content.(EcosystemRepositorySummaryStore)
	return store
}
