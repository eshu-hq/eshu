// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ecosystemDependencyGraphReadFailedMessage is the fixed body of a failed
// graph or summary read on GET /api/v0/ecosystem/dependency-graph. The
// backend error can quote Cypher, SQL, and hosts, so it goes on the handler
// span, never into the body.
const ecosystemDependencyGraphReadFailedMessage = "ecosystem dependency graph read failed"

// The three validated scopes of the dependency graph read.
const (
	ecosystemScopePlatform  = "platform"
	ecosystemScopeConnected = "connected"
	ecosystemScopeAll       = "all"
)

// Bounds for the single-call graph read. The repository cap bounds the
// response; the scan cap bounds the wider pre-filter read a match pattern
// needs; the edge cap bounds each edge statement. Crossing any bound sets
// truncated instead of silently returning a partial graph as complete.
const (
	ecosystemDependencyGraphMaxRepositories     = 1000
	ecosystemDependencyGraphMaxScanRepositories = 5000
	ecosystemDependencyGraphMaxEdges            = 10000
	ecosystemDependencyGraphMaxMatchPatterns    = 32
	ecosystemDependencyGraphEntityTypeLimit     = 10
)

// EcosystemRepositorySummaryStore is the bounded batch summary port the
// dependency graph uses when include_summaries is true. One call covers the
// whole returned repository set; the content reader implements it in at
// most three Postgres statements, so the route never reads summaries one
// repository at a time.
type EcosystemRepositorySummaryStore interface {
	RepositoriesCoverage(ctx context.Context, repoIDs []string) (map[string]RepositoryContentCoverage, error)
}

// ecosystemDependencyGraphParams is the validated request shape.
type ecosystemDependencyGraphParams struct {
	scope            string
	matchPatterns    []string
	includeSummaries bool
}

// ecosystemDependencyGraphResponse is the data payload of
// GET /api/v0/ecosystem/dependency-graph.
type ecosystemDependencyGraphResponse struct {
	Org          string                               `json:"org"`
	GeneratedAt  string                               `json:"generated_at"`
	Scope        string                               `json:"scope"`
	TotalRepos   int                                  `json:"total_repos"`
	Truncated    bool                                 `json:"truncated"`
	Repositories []ecosystemDependencyGraphRepository `json:"repositories"`
}

// ecosystemDependencyGraphRepository is one repository in the graph. The
// summary fields are pointers and slices with omitempty so
// include_summaries=false (and a repository with no stored coverage) omits
// them instead of claiming zero counts.
type ecosystemDependencyGraphRepository struct {
	ID           string                         `json:"id"`
	Name         string                         `json:"name"`
	RepoSlug     string                         `json:"repo_slug"`
	FileCount    *int                           `json:"file_count,omitempty"`
	EntityCount  *int                           `json:"entity_count,omitempty"`
	Languages    []string                       `json:"languages,omitempty"`
	EntityTypes  []string                       `json:"entity_types,omitempty"`
	Dependencies []string                       `json:"dependencies"`
	Edges        []ecosystemDependencyGraphEdge `json:"edges"`
}

// ecosystemDependencyGraphEdge is one outgoing verified cross-repo edge.
type ecosystemDependencyGraphEdge struct {
	Target     string `json:"target"`
	TargetID   string `json:"target_id"`
	Verb       string `json:"verb"`
	SourceTool string `json:"source_tool"`
}

// getEcosystemDependencyGraph returns the bounded, single-call ecosystem
// dependency graph: the repositories in the requested scope, each with its
// outgoing verified cross-repo edges and, by default, a compact content
// summary. GET /api/v0/ecosystem/dependency-graph
//
// The graph reads bind the caller's repository grant on both edge endpoints
// before LIMIT, and the Postgres summary read runs once over exactly the
// returned, grant-bound repository ids. A scoped caller with no grant gets
// an empty graph without any backend read.
func (h *InfraHandler) getEcosystemDependencyGraph(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryEcosystemDependencyGraph,
		"GET /api/v0/ecosystem/dependency-graph",
		"platform_impact.context_overview",
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.context_overview") {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"ecosystem dependency graph requires authoritative platform context truth",
			"unsupported_capability",
			"platform_impact.context_overview",
			h.profile(),
			querycontract.RequiredProfile("platform_impact.context_overview"),
		)
		return
	}

	params, err := parseEcosystemDependencyGraphParams(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	started := time.Now()
	outcome := telemetry.EcosystemDependencyGraphOutcomeError
	defer func() {
		h.Instruments.RecordEcosystemDependencyGraph(r.Context(), params.scope, outcome, time.Since(started))
	}()

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	recordScopeGrantInlineCap(r.Context(), h.Instruments, access, "infra_ecosystem_dependency_graph")
	if access.Empty() {
		outcome = telemetry.EcosystemDependencyGraphOutcomeOK
		WriteSuccess(w, r, http.StatusOK,
			emptyEcosystemDependencyGraph(params.scope, time.Now().UTC()),
			ecosystemDependencyGraphTruth(h.profile(), access, false))
		return
	}
	if h.Neo4j == nil {
		WriteError(w, http.StatusServiceUnavailable, "ecosystem dependency graph is unavailable")
		return
	}

	scanLimit := ecosystemDependencyGraphMaxRepositories
	if len(params.matchPatterns) > 0 {
		scanLimit = ecosystemDependencyGraphMaxScanRepositories
	}
	repos, err := h.fetchEcosystemRepositories(r.Context(), params.scope, access, scanLimit+1)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}
	truncated := len(repos) > scanLimit
	if truncated {
		repos = repos[:scanLimit]
	}

	// Select first, then read edges: the scope statement picks the
	// repository set (the connected scope's own EXISTS signals already
	// include SATISFIED_BY endpoints), match narrows it, and only then do
	// the edge reads run, anchored on exactly the selected repository ids.
	// A narrow match therefore never races the global edge cap.
	repos = filterEcosystemRepositoriesByMatch(repos, params.matchPatterns)
	sortEcosystemRepositories(repos)
	if len(repos) > ecosystemDependencyGraphMaxRepositories {
		truncated = true
		repos = repos[:ecosystemDependencyGraphMaxRepositories]
	}

	edges, edgeTruncated, err := h.fetchAllEcosystemEdges(r.Context(), access, ecosystemRepositoryIDs(repos))
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}
	truncated = truncated || edgeTruncated

	if params.scope == ecosystemScopeConnected {
		// Admit edge endpoints the scan bound may have cut, then re-apply
		// match, ordering, and the repository cap so the merged set keeps
		// the same contract as the selected set.
		repos = mergeEcosystemEdgeEndpoints(repos, edges)
		repos = filterEcosystemRepositoriesByMatch(repos, params.matchPatterns)
		sortEcosystemRepositories(repos)
		if len(repos) > ecosystemDependencyGraphMaxRepositories {
			truncated = true
			repos = repos[:ecosystemDependencyGraphMaxRepositories]
		}
	}

	summaries, err := h.loadEcosystemSummaries(r.Context(), repos, access, params.includeSummaries)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}

	response := assembleEcosystemDependencyGraph(
		repos, edges, summaries, params.includeSummaries, params.scope, truncated, time.Now().UTC(),
	)
	if response.Truncated {
		h.ecosystemLogger().WarnContext(r.Context(), "ecosystem dependency graph truncated",
			slog.String("scope", params.scope),
			slog.Int("returned_repositories", response.TotalRepos),
			slog.Int("repository_cap", ecosystemDependencyGraphMaxRepositories),
			slog.Int("edge_cap", ecosystemDependencyGraphMaxEdges),
		)
	}
	outcome = telemetry.EcosystemDependencyGraphOutcomeOK
	WriteSuccess(w, r, http.StatusOK, response, ecosystemDependencyGraphTruth(h.profile(), access, response.Truncated))
}

// ecosystemDependencyGraphTruth builds the truth envelope for
// GET /api/v0/ecosystem/dependency-graph. The graph is resolved from
// bounded cross-repository dependency edges plus the batch content
// summaries, so the reason names that resolution instead of the overview's
// per-label counters. A scoped caller downgrades to derived (the result is
// grant-bound), and a truncated result downgrades to partial with an
// explicit truncation note so a cut graph never reads as complete.
func ecosystemDependencyGraphTruth(
	profile QueryProfile, access querycontract.RepositoryAccessFilter, truncated bool,
) *TruthEnvelope {
	reason := "resolved from bounded cross-repository dependency edges and batch repository content summaries"
	if access.Scoped() {
		reason += " restricted to the caller's granted repositories"
	}
	if truncated {
		reason += "; result truncated at the dependency-graph repository or edge bound"
	}
	truth := BuildTruthEnvelope(profile, "platform_impact.context_overview", TruthBasisHybrid, reason)
	if access.Scoped() {
		truth.Level = minTruthLevel(truth.Level, TruthLevelDerived)
	}
	if truncated {
		truth.Level = minTruthLevel(truth.Level, querycontract.TruthLevelPartial)
	}
	return truth
}

func (h *InfraHandler) ecosystemLogger() *slog.Logger {
	if h != nil && h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

// parseEcosystemDependencyGraphParams validates scope, match, and
// include_summaries fail-closed: any value outside the documented set is a
// 400 before any backend read.
func parseEcosystemDependencyGraphParams(r *http.Request) (ecosystemDependencyGraphParams, error) {
	query := r.URL.Query()
	params := ecosystemDependencyGraphParams{scope: ecosystemScopeConnected, includeSummaries: true}
	if raw := strings.TrimSpace(query.Get("scope")); raw != "" {
		params.scope = raw
	}
	switch params.scope {
	case ecosystemScopePlatform, ecosystemScopeConnected, ecosystemScopeAll:
	default:
		return ecosystemDependencyGraphParams{}, fmt.Errorf("unsupported scope %q", params.scope)
	}
	if raw := query.Get("include_summaries"); raw != "" {
		switch raw {
		case "true":
			params.includeSummaries = true
		case "false":
			params.includeSummaries = false
		default:
			return ecosystemDependencyGraphParams{}, fmt.Errorf("include_summaries must be true or false")
		}
	}
	if raw := query.Get("match"); raw != "" {
		parts := strings.Split(raw, ",")
		if len(parts) > ecosystemDependencyGraphMaxMatchPatterns {
			return ecosystemDependencyGraphParams{}, fmt.Errorf("match supports at most %d patterns", ecosystemDependencyGraphMaxMatchPatterns)
		}
		for _, part := range parts {
			pattern := strings.TrimSpace(part)
			if pattern == "" {
				return ecosystemDependencyGraphParams{}, fmt.Errorf("match patterns must not be empty")
			}
			if _, err := path.Match(pattern, ""); err != nil {
				return ecosystemDependencyGraphParams{}, fmt.Errorf("invalid match pattern %q", pattern)
			}
			params.matchPatterns = append(params.matchPatterns, pattern)
		}
	}
	return params, nil
}

// ecosystemRepositoryIDs projects the selected repository rows to their
// ids for the anchored edge reads.
func ecosystemRepositoryIDs(repos []ecosystemRepoRow) []string {
	ids := make([]string, 0, len(repos))
	for _, repo := range repos {
		ids = append(ids, repo.ID)
	}
	return ids
}

// fetchAllEcosystemEdges runs the direct-edge and SATISFIED_BY statements
// anchored on the selected repository ids, each bounded at the edge cap
// with a limit+1 truncation probe. An empty selection reads no edges.
func (h *InfraHandler) fetchAllEcosystemEdges(
	ctx context.Context, access querycontract.RepositoryAccessFilter, repoIDs []string,
) ([]ecosystemEdgeRow, bool, error) {
	if len(repoIDs) == 0 {
		return nil, false, nil
	}
	direct, err := h.fetchEcosystemEdges(ctx, ecosystemEdgesCypher(access), access, repoIDs, ecosystemDependencyGraphMaxEdges+1)
	if err != nil {
		return nil, false, err
	}
	satisfiedBy, err := h.fetchEcosystemEdges(ctx, ecosystemSatisfiedByEdgesCypher(access), access, repoIDs, ecosystemDependencyGraphMaxEdges+1)
	if err != nil {
		return nil, false, err
	}
	truncated := len(direct) > ecosystemDependencyGraphMaxEdges || len(satisfiedBy) > ecosystemDependencyGraphMaxEdges
	if len(direct) > ecosystemDependencyGraphMaxEdges {
		direct = direct[:ecosystemDependencyGraphMaxEdges]
	}
	if len(satisfiedBy) > ecosystemDependencyGraphMaxEdges {
		satisfiedBy = satisfiedBy[:ecosystemDependencyGraphMaxEdges]
	}
	return append(direct, satisfiedBy...), truncated, nil
}

// loadEcosystemSummaries performs the single batch summary read over the
// final repository set. The ids are the grant-bound graph results, and a
// scoped caller re-checks each id against its grant before the read, so the
// Postgres statement can only ever see visible repositories.
func (h *InfraHandler) loadEcosystemSummaries(
	ctx context.Context,
	repos []ecosystemRepoRow,
	access querycontract.RepositoryAccessFilter,
	include bool,
) (map[string]RepositoryContentCoverage, error) {
	if !include || h == nil || h.EcosystemSummaries == nil || len(repos) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(repos))
	for _, repo := range repos {
		if access.Scoped() && !access.AllowsRepositoryID(repo.ID) {
			continue
		}
		ids = append(ids, repo.ID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	summaries, err := h.EcosystemSummaries.RepositoriesCoverage(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("ecosystem dependency graph summaries: %w", err)
	}
	return summaries, nil
}

// mergeEcosystemEdgeEndpoints admits edge endpoints the scope's repository
// statement could not return (a SATISFIED_BY-only repository under the
// connected scope), deduplicated by repository id.
func mergeEcosystemEdgeEndpoints(repos []ecosystemRepoRow, edges []ecosystemEdgeRow) []ecosystemRepoRow {
	seen := make(map[string]struct{}, len(repos))
	for _, repo := range repos {
		seen[repo.ID] = struct{}{}
	}
	add := func(id, name, slug string) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		repos = append(repos, ecosystemRepoRow{ID: id, Name: name, RepoSlug: slug})
	}
	for _, edge := range edges {
		add(edge.SourceID, edge.SourceName, edge.SourceSlug)
		add(edge.TargetID, edge.TargetName, edge.TargetSlug)
	}
	return repos
}

// filterEcosystemRepositoriesByMatch keeps repositories whose name or slug
// matches at least one glob, and deduplicates by id.
func filterEcosystemRepositoriesByMatch(repos []ecosystemRepoRow, patterns []string) []ecosystemRepoRow {
	seen := make(map[string]struct{}, len(repos))
	filtered := make([]ecosystemRepoRow, 0, len(repos))
	for _, repo := range repos {
		if _, dup := seen[repo.ID]; dup {
			continue
		}
		seen[repo.ID] = struct{}{}
		if len(patterns) > 0 && !ecosystemRepositoryMatches(repo, patterns) {
			continue
		}
		filtered = append(filtered, repo)
	}
	return filtered
}

func ecosystemRepositoryMatches(repo ecosystemRepoRow, patterns []string) bool {
	for _, pattern := range patterns {
		if ok, _ := path.Match(pattern, repo.Name); ok {
			return true
		}
		if ok, _ := path.Match(pattern, repo.RepoSlug); ok {
			return true
		}
	}
	return false
}

func sortEcosystemRepositories(repos []ecosystemRepoRow) {
	sort.Slice(repos, func(i, j int) bool {
		if repos[i].Name != repos[j].Name {
			return repos[i].Name < repos[j].Name
		}
		return repos[i].ID < repos[j].ID
	})
}

// emptyEcosystemDependencyGraph is the empty-grant (and zero-result) shape:
// a real 200 with no repositories, never an error.
func emptyEcosystemDependencyGraph(scope string, now time.Time) ecosystemDependencyGraphResponse {
	return ecosystemDependencyGraphResponse{
		Org:          "",
		GeneratedAt:  now.Format(time.RFC3339),
		Scope:        scope,
		TotalRepos:   0,
		Truncated:    false,
		Repositories: []ecosystemDependencyGraphRepository{},
	}
}
