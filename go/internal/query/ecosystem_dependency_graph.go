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
	"strconv"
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

// Bounds for the paged graph read. The page limit bounds one response; the
// scan cap bounds the wider pre-filter read a match pattern needs; the edge
// cap bounds each edge statement. truncated stays true both on an ordinary
// next page (has_more with a keyset cursor) and when a scan or edge bound
// cuts the graph, for backward compatibility; edges_truncated distinguishes
// the edge-cap case, and the truth reason reserves its bound-truncation
// note for a crossed scan or edge bound instead of ordinary paging.
const (
	ecosystemDependencyGraphDefaultLimit        = 200
	ecosystemDependencyGraphMaxLimit            = 500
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
	includeEdges     bool
	limit            int
	cursor           ecosystemDependencyGraphCursor
	hasCursor        bool
}

// ecosystemDependencyGraphResponse is the data payload of
// GET /api/v0/ecosystem/dependency-graph. TotalRepos stays the page size
// for backward compatibility; TotalCount is the whole scope, grant, and
// match set across pages, and NextCursor is present only when HasMore.
// Truncated is true when HasMore or a scan or edge bound cut the graph;
// EdgesTruncated is present and true only when an edge statement crossed
// its bound, so callers can tell an ordinary page from a capped edge set.
type ecosystemDependencyGraphResponse struct {
	Org            string                               `json:"org"`
	GeneratedAt    string                               `json:"generated_at"`
	Scope          string                               `json:"scope"`
	TotalRepos     int                                  `json:"total_repos"`
	TotalCount     int                                  `json:"total_count"`
	HasMore        bool                                 `json:"has_more"`
	NextCursor     string                               `json:"next_cursor,omitempty"`
	Truncated      bool                                 `json:"truncated"`
	EdgesTruncated bool                                 `json:"edges_truncated,omitempty"`
	Repositories   []ecosystemDependencyGraphRepository `json:"repositories"`
}

// ecosystemDependencyGraphRepository is one repository in the graph. The
// summary fields are pointers and slices with omitempty so
// include_summaries=false (and a repository with no stored coverage) omits
// them instead of claiming zero counts. Edges is a pointer for the same
// reason: include_edges=false leaves it nil so the key disappears, while
// the default points at a slice that still serializes as [] when empty.
type ecosystemDependencyGraphRepository struct {
	ID           string                          `json:"id"`
	Name         string                          `json:"name"`
	RepoSlug     string                          `json:"repo_slug"`
	FileCount    *int                            `json:"file_count,omitempty"`
	EntityCount  *int                            `json:"entity_count,omitempty"`
	Languages    []string                        `json:"languages,omitempty"`
	EntityTypes  []string                        `json:"entity_types,omitempty"`
	Dependencies []string                        `json:"dependencies"`
	Edges        *[]ecosystemDependencyGraphEdge `json:"edges,omitempty"`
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
			ecosystemDependencyGraphTruth(h.profile(), access, false, false))
		return
	}
	if h.Neo4j == nil {
		WriteError(w, http.StatusServiceUnavailable, "ecosystem dependency graph is unavailable")
		return
	}

	// Select the page first, then read edges: the scope statement picks the
	// repository set (the connected scope's own EXISTS signals already
	// include both endpoints of every direct and SATISFIED_BY edge, so an
	// endpoint outside this page belongs to its own later page instead of
	// being merged here), and only then do the edge reads run, anchored on
	// exactly the page's repository ids. A narrow match therefore never
	// races the global edge cap.
	repos, totalCount, hasMore, nextCursor, scanTruncated, scanLimit, err := h.selectEcosystemRepositoryPage(r.Context(), params, access)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}

	edges, edgeTruncated, err := h.fetchAllEcosystemEdges(r.Context(), access, ecosystemRepositoryIDs(repos))
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}
	truncated := hasMore || edgeTruncated || scanTruncated

	summaries, err := h.loadEcosystemSummaries(r.Context(), repos, access, params.includeSummaries)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", ecosystemDependencyGraphReadFailedMessage)
		return
	}

	response := assembleEcosystemDependencyGraph(
		repos, edges, summaries, params.includeSummaries, params.includeEdges, params.scope, truncated, time.Now().UTC(),
	)
	response.TotalCount = totalCount
	response.HasMore = hasMore
	response.NextCursor = nextCursor
	response.EdgesTruncated = edgeTruncated
	if edgeTruncated || scanTruncated {
		h.ecosystemLogger().WarnContext(r.Context(), "ecosystem dependency graph truncated",
			slog.String("scope", params.scope),
			slog.Int("returned_repositories", response.TotalRepos),
			slog.Int("repository_cap", scanLimit),
			slog.Int("edge_cap", ecosystemDependencyGraphMaxEdges),
		)
	}
	outcome = telemetry.EcosystemDependencyGraphOutcomeOK
	WriteSuccess(w, r, http.StatusOK, response,
		ecosystemDependencyGraphTruth(h.profile(), access, response.Truncated, edgeTruncated || scanTruncated))
}

// selectEcosystemRepositoryPage returns one keyset page plus the total
// count of the whole scope, grant, and match set. Without match patterns
// the graph applies the cursor predicate and a matching grant-bound
// count(r) read covers all pages, so a cursor can advance past any single
// LIMIT. With match patterns the bounded scan is filtered in Go first, so
// total_count, cursor, and limit all apply after match filtering; a scan
// that hits its cap reports scanTruncated because its count is then a
// lower bound.
func (h *InfraHandler) selectEcosystemRepositoryPage(
	ctx context.Context, params ecosystemDependencyGraphParams, access querycontract.RepositoryAccessFilter,
) ([]ecosystemRepoRow, int, bool, string, bool, int, error) {
	if len(params.matchPatterns) == 0 {
		fetched, err := h.fetchEcosystemRepositories(ctx, params.scope, access, params.limit+1, params.cursor, params.hasCursor)
		if err != nil {
			return nil, 0, false, "", false, params.limit, err
		}
		totalCount, err := h.fetchEcosystemRepositoryCount(ctx, params.scope, access)
		if err != nil {
			return nil, 0, false, "", false, params.limit, err
		}
		// Keep Cypher's ORDER BY name, id order: a Go re-sort could move a
		// non-ASCII name across the page boundary, and then next_cursor
		// would no longer name the exact maximum row Cypher returned.
		page, hasMore, nextCursor := pageEcosystemRepositories(fetched, params.limit)
		return page, totalCount, hasMore, nextCursor, false, params.limit, nil
	}
	scanLimit := ecosystemDependencyGraphMaxScanRepositories
	fetched, err := h.fetchEcosystemRepositories(
		ctx, params.scope, access, scanLimit+1, ecosystemDependencyGraphCursor{}, false,
	)
	if err != nil {
		return nil, 0, false, "", false, scanLimit, err
	}
	scanTruncated := len(fetched) > scanLimit
	if scanTruncated {
		fetched = fetched[:scanLimit]
	}
	filtered := filterEcosystemRepositoriesByMatch(fetched, params.matchPatterns)
	sortEcosystemRepositories(filtered)
	totalCount := len(filtered)
	if params.hasCursor {
		filtered = filterEcosystemRepositoriesAfterCursor(filtered, params.cursor)
	}
	page, hasMore, nextCursor := pageEcosystemRepositories(filtered, params.limit)
	return page, totalCount, hasMore, nextCursor, scanTruncated, scanLimit, nil
}

// ecosystemDependencyGraphTruth builds the truth envelope for
// GET /api/v0/ecosystem/dependency-graph. The graph is resolved from
// bounded cross-repository dependency edges plus the batch content
// summaries, so the reason names that resolution instead of the overview's
// per-label counters. A scoped caller downgrades to derived (the result is
// grant-bound), and a truncated result downgrades to partial. The reason
// separates the two truncated cases: boundTruncated (a scan or edge bound
// cut the graph) carries the bound-truncation note, while an ordinary
// has_more page carries a paging note naming next_cursor.
func ecosystemDependencyGraphTruth(
	profile QueryProfile, access querycontract.RepositoryAccessFilter, truncated, boundTruncated bool,
) *TruthEnvelope {
	reason := "resolved from bounded cross-repository dependency edges and batch repository content summaries"
	if access.Scoped() {
		reason += " restricted to the caller's granted repositories"
	}
	switch {
	case boundTruncated:
		reason += "; result truncated at the dependency-graph repository or edge bound"
	case truncated:
		reason += "; page of a larger result set, follow next_cursor for the remaining repositories"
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

// parseEcosystemDependencyGraphParams validates scope, match,
// include_summaries, include_edges, limit, and cursor fail-closed: any
// value outside the documented set is a 400 before any backend read.
func parseEcosystemDependencyGraphParams(r *http.Request) (ecosystemDependencyGraphParams, error) {
	query := r.URL.Query()
	params := ecosystemDependencyGraphParams{
		scope: ecosystemScopeConnected, includeSummaries: true, includeEdges: true,
		limit: ecosystemDependencyGraphDefaultLimit,
	}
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
	if raw := query.Get("include_edges"); raw != "" {
		switch raw {
		case "true":
			params.includeEdges = true
		case "false":
			params.includeEdges = false
		default:
			return ecosystemDependencyGraphParams{}, fmt.Errorf("include_edges must be true or false")
		}
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 || limit > ecosystemDependencyGraphMaxLimit {
			return ecosystemDependencyGraphParams{}, fmt.Errorf(
				"limit must be a positive integer at most %d", ecosystemDependencyGraphMaxLimit)
		}
		params.limit = limit
	}
	if raw := query.Get("cursor"); raw != "" {
		cursor, err := decodeEcosystemDependencyGraphCursor(raw)
		if err != nil {
			return ecosystemDependencyGraphParams{}, err
		}
		params.cursor = cursor
		params.hasCursor = true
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
		TotalCount:   0,
		HasMore:      false,
		Truncated:    false,
		Repositories: []ecosystemDependencyGraphRepository{},
	}
}
