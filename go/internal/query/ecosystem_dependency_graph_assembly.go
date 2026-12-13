// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ecosystemDependencyGraphCursor is the decoded keyset cursor: the (name,
// id) of the last repository of the previous page, in ORDER BY name, id
// order. It travels as base64url-encoded JSON so callers treat it as opaque.
type ecosystemDependencyGraphCursor struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// encodeEcosystemDependencyGraphCursor renders the opaque next_cursor for
// the page ending at repo.
func encodeEcosystemDependencyGraphCursor(repo ecosystemRepoRow) string {
	raw, err := json.Marshal(ecosystemDependencyGraphCursor{Name: repo.Name, ID: repo.ID})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeEcosystemDependencyGraphCursor parses a caller-supplied cursor
// fail-closed: bad base64url, non-JSON, unknown fields, or a missing id are
// all malformed input, never a silent restart from the first page.
func decodeEcosystemDependencyGraphCursor(raw string) (ecosystemDependencyGraphCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(raw)
		if err != nil {
			return ecosystemDependencyGraphCursor{}, fmt.Errorf("invalid cursor")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(decoded))
	decoder.DisallowUnknownFields()
	var cursor ecosystemDependencyGraphCursor
	if err := decoder.Decode(&cursor); err != nil || decoder.More() {
		return ecosystemDependencyGraphCursor{}, fmt.Errorf("invalid cursor")
	}
	if cursor.ID == "" {
		return ecosystemDependencyGraphCursor{}, fmt.Errorf("invalid cursor")
	}
	return cursor, nil
}

// ecosystemRepositoryAfterCursor reports whether repo sorts strictly after
// the cursor in (name, id) order, matching the Cypher keyset predicate.
func ecosystemRepositoryAfterCursor(repo ecosystemRepoRow, cursor ecosystemDependencyGraphCursor) bool {
	return repo.Name > cursor.Name || (repo.Name == cursor.Name && repo.ID > cursor.ID)
}

// filterEcosystemRepositoriesAfterCursor keeps the sorted repositories
// strictly after the cursor. It serves the match path, where filtering
// happens in Go after the bounded scan.
func filterEcosystemRepositoriesAfterCursor(
	repos []ecosystemRepoRow, cursor ecosystemDependencyGraphCursor,
) []ecosystemRepoRow {
	filtered := make([]ecosystemRepoRow, 0, len(repos))
	for _, repo := range repos {
		if ecosystemRepositoryAfterCursor(repo, cursor) {
			filtered = append(filtered, repo)
		}
	}
	return filtered
}

// pageEcosystemRepositories slices one sorted, cursor-filtered repository
// list to a page. Callers over-fetch by one row where the backend allows
// it, so a list longer than limit proves has_more and yields the
// next_cursor from the page's last repository.
func pageEcosystemRepositories(repos []ecosystemRepoRow, limit int) ([]ecosystemRepoRow, bool, string) {
	if len(repos) <= limit {
		return repos, false, ""
	}
	page := repos[:limit]
	return page, true, encodeEcosystemDependencyGraphCursor(page[len(page)-1])
}

// assembleEcosystemDependencyGraph is the pure assembly step: it attaches
// each repository's deduplicated, deterministically sorted outgoing edges
// and dependencies, folds in any loaded summary, and derives org. It is
// kept free of backend reads so the 350-repo assembly cost is benchmarkable.
func assembleEcosystemDependencyGraph(
	repos []ecosystemRepoRow,
	edges []ecosystemEdgeRow,
	summaries map[string]RepositoryContentCoverage,
	includeSummaries bool,
	includeEdges bool,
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
		}
		var entryEdges []ecosystemDependencyGraphEdge
		if includeEdges {
			entryEdges = make([]ecosystemDependencyGraphEdge, 0)
			entry.Edges = &entryEdges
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
			if includeEdges {
				entryEdges = append(entryEdges, ecosystemDependencyGraphEdge{
					Target:     target,
					TargetID:   edge.TargetID,
					Verb:       edge.Verb,
					SourceTool: edge.SourceTool,
				})
				entry.Edges = &entryEdges
			}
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

// filterEcosystemEdges applies the verbs and exclude_tools filters to rows
// the graph returned, so a backend that ignores the Cypher predicates cannot
// widen the response. An unstamped SATISFIED_BY edge reports crossplane, so
// it is judged by that tool, matching the projection and the Cypher.
func filterEcosystemEdges(edges []ecosystemEdgeRow, filter ecosystemEdgeFilter) []ecosystemEdgeRow {
	if len(filter.verbs) == 0 && len(filter.excludeTools) == 0 {
		return edges
	}
	verbs := make(map[string]struct{}, len(filter.verbs))
	for _, verb := range filter.verbs {
		verbs[verb] = struct{}{}
	}
	excluded := make(map[string]struct{}, len(filter.excludeTools))
	for _, tool := range filter.excludeTools {
		excluded[tool] = struct{}{}
	}
	kept := make([]ecosystemEdgeRow, 0, len(edges))
	for _, edge := range edges {
		if _, ok := verbs[edge.Verb]; len(verbs) > 0 && !ok {
			continue
		}
		tool := edge.SourceTool
		if edge.Verb == ecosystemSatisfiedByVerb && tool == "" {
			tool = "crossplane"
		}
		if _, drop := excluded[tool]; drop {
			continue
		}
		kept = append(kept, edge)
	}
	return kept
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
