// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/repository/readmodel"
)

// Name, org, stub-inclusion, and compact projection filters for the repository
// list route (#10603, #12710). The handler keeps the route wiring and the
// COUNT/page queries; this file holds the filter parsing, predicate
// composition, and compact shaping so the handler stays near its size cap.

// repositoryListMaxNameLength and repositoryListMaxOrgLength bound the list
// filter inputs: a longer value answers 400 instead of scanning unbounded text.
const (
	repositoryListMaxNameLength = 200
	repositoryListMaxOrgLength  = 200
)

// Repository list row projections. The HTTP route defaults to full (today's
// bytes); the MCP route builders default to compact (the discovery set).
// The handler default is full; unknown values answer 400.
const (
	repositoryListProjectionFull    = "full"
	repositoryListProjectionCompact = "compact"
)

// repositoryListFilter holds the validated query filters for
// GET /api/v0/repositories.
type repositoryListFilter struct {
	Name         string
	Org          string
	Projection   string
	IncludeStubs bool
}

// parseRepositoryListFilter reads the optional name substring filter, org
// owner prefix filter, include_stubs flag, and row projection off r. Empty or
// whitespace-only input means absent for name, org, and projection (default
// full). Over-long/malformed filters, invalid boolean values, or unknown
// projections answer 400 and report false.
func parseRepositoryListFilter(w http.ResponseWriter, r *http.Request) (repositoryListFilter, bool) {
	name := querycontract.QueryParam(r, "name")
	if len(name) > repositoryListMaxNameLength {
		querycontract.WriteError(w, http.StatusBadRequest, repositoryListNameFailedMessage)
		return repositoryListFilter{}, false
	}
	org := strings.ToLower(querycontract.QueryParam(r, "org"))
	if len(org) > repositoryListMaxOrgLength || invalidRepositoryListOrg(org) {
		querycontract.WriteError(w, http.StatusBadRequest, repositoryListOrgFailedMessage)
		return repositoryListFilter{}, false
	}
	includeStubs := false
	if r.URL.Query().Has("include_stubs") {
		parsed, err := strconv.ParseBool(querycontract.QueryParam(r, "include_stubs"))
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, repositoryListIncludeStubsFailedMessage)
			return repositoryListFilter{}, false
		}
		includeStubs = parsed
	}
	projection := querycontract.QueryParam(r, "projection")
	switch projection {
	case "":
		projection = repositoryListProjectionFull
	case repositoryListProjectionFull, repositoryListProjectionCompact:
	default:
		querycontract.WriteError(w, http.StatusBadRequest, repositoryListProjectionFailedMessage)
		return repositoryListFilter{}, false
	}
	return repositoryListFilter{
		Name:         name,
		Org:          org,
		Projection:   projection,
		IncludeStubs: includeStubs,
	}, true
}

func invalidRepositoryListOrg(org string) bool {
	if org == "" {
		return false
	}
	return strings.HasPrefix(org, "/") ||
		strings.HasSuffix(org, "/") ||
		strings.Contains(org, "//") ||
		strings.ContainsAny(org, ":\\")
}

// repositoryListIndexedCondition excludes unindexed stub and empty-name
// placeholder Repository nodes by default (#12710) while preserving retired
// repositories (retirement/repository, #7766).
const repositoryListIndexedCondition = `(coalesce(r.name, '') <> '' AND coalesce(r.evidence_source, '') IN ['projector/canonical', 'retirement/repository'])`

// repositoryListNameCondition is the Cypher substring predicate matching the
// pre-lowercased $name_contains parameter against the repository name or
// repo slug.
const repositoryListNameCondition = `(toLower(r.name) CONTAINS $name_contains OR toLower(coalesce(r.repo_slug, '')) CONTAINS $name_contains)`

// repositoryListOrgCondition matches repositories whose repo_slug starts with
// $org_prefix (org/) or, when repo_slug carries no namespace separator, whose
// remote_url carries a /org/ or :org/ owner boundary (#12710).
const repositoryListOrgCondition = `(toLower(coalesce(r.repo_slug, '')) STARTS WITH $org_prefix OR (NOT (coalesce(r.repo_slug, '') CONTAINS '/') AND (toLower(coalesce(r.remote_url, '')) CONTAINS $org_remote_slash OR toLower(coalesce(r.remote_url, '')) CONTAINS $org_remote_colon)))`

// repositoryListWhereClause composes the caller's access filter with the
// default indexed-only guard (unless IncludeStubs is true) and any optional
// name/org predicates so all bind before the COUNT and page queries.
func repositoryListWhereClause(access querycontract.RepositoryAccessFilter, filter repositoryListFilter) string {
	clauses := make([]string, 0, 4)
	if access.Scoped() {
		clauses = append(clauses, access.GraphCondition("r"))
	}
	if !filter.IncludeStubs {
		clauses = append(clauses, repositoryListIndexedCondition)
	}
	if filter.Name != "" {
		clauses = append(clauses, repositoryListNameCondition)
	}
	if filter.Org != "" {
		clauses = append(clauses, repositoryListOrgCondition)
	}
	if len(clauses) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(clauses, " AND ")
}

// bindRepositoryListFilterParams binds the pre-lowercased name and org filter
// parameters onto params when present.
func bindRepositoryListFilterParams(params map[string]any, filter repositoryListFilter) map[string]any {
	if filter.Name != "" {
		if params == nil {
			params = map[string]any{}
		}
		params["name_contains"] = strings.ToLower(filter.Name)
	}
	if filter.Org != "" {
		if params == nil {
			params = map[string]any{}
		}
		prefix := filter.Org + "/"
		params["org_prefix"] = prefix
		params["org_remote_slash"] = "/" + prefix
		params["org_remote_colon"] = ":" + prefix
	}
	return params
}

// repositoryListGraphParams binds the page window, the caller's grant arrays,
// and any active list filter parameters.
func repositoryListGraphParams(access querycontract.RepositoryAccessFilter, page readmodel.ListPage, filter repositoryListFilter) map[string]any {
	params := access.GraphParams(map[string]any{"offset": page.Offset, "limit": page.Limit + 1})
	return bindRepositoryListFilterParams(params, filter)
}

// projectCompactRepositoryRow reduces an annotated row to the discovery set:
// identity plus index_state. Everything else is drilldown data served by the
// per-repository tools (get_repository_stats names the drilldown).
func projectCompactRepositoryRow(repo map[string]any) map[string]any {
	return map[string]any{
		"id":          repo["id"],
		"name":        repo["name"],
		"repo_slug":   repo["repo_slug"],
		"index_state": repo["index_state"],
	}
}

// annotateListPageCompact annotates one repository list page for the compact
// projection: retirement only (index_state derives there), without the
// selection aggregate. The retirement detail block and the
// derivation-only evidence source are dropped; the caller projects each row
// to the discovery set. Entries never serve with evidence silently missing:
// a failing tombstone read stops the page with its stage, as in full rows.
func annotateListPageCompact(
	ctx context.Context,
	retirements PageRetirementReader,
	repos []map[string]any,
) ([]map[string]any, listAnnotationStage, error) {
	annotated, err := annotateListRepositoriesWithRetirement(ctx, retirements, repos)
	if err != nil {
		return nil, listAnnotationRetirement, err
	}
	compact := make([]map[string]any, 0, len(annotated))
	for _, repo := range annotated {
		delete(repo, "evidence_source")
		delete(repo, "retirement")
		compact = append(compact, projectCompactRepositoryRow(repo))
	}
	return compact, 0, nil
}

// repositoryInventoryResponseWithProjection wraps the bounded repository list
// page and echoes the served projection so callers can tell a compact
// discovery page from a full one. The projection key is additive: rows and
// every other envelope field keep today's shape under full.
func repositoryInventoryResponseWithProjection(repos []map[string]any, page readmodel.ListPage, truncated bool, total int, projection string, extraPartialReasons ...string) map[string]any {
	response := repositoryInventoryResponse(repos, page, truncated, total, extraPartialReasons...)
	response["projection"] = projection
	return response
}

// repositoryCountCypher is the bounded COUNT query used to populate the total
// field on the repository list response independently of the page size. It runs
// in a few milliseconds on production-scale graphs because it uses the same
// Repository node scan that the backing store optimises for label counts.
const repositoryCountCypher = `MATCH (r:Repository) RETURN count(r) AS total`

// queryRepositoryTotal runs a bounded COUNT query and returns the true number
// of Repository nodes visible to the caller. A failed or malformed count is an
// error rather than an exact zero because zero is a valid, materially different
// inventory result. The COUNT carries the same predicate as the page query
// (grant, default stub/empty-name exclusion, name, and org), so total stays
// exact for the filtered set.
func queryRepositoryTotal(ctx context.Context, graph querycontract.GraphQuery, access querycontract.RepositoryAccessFilter, filter repositoryListFilter) (int, error) {
	var cypher string
	var params map[string]any
	if where := repositoryListWhereClause(access, filter); where != "" {
		cypher = fmt.Sprintf(
			`MATCH (r:Repository) %s RETURN count(r) AS total`,
			where,
		)
		params = bindRepositoryListFilterParams(access.GraphParams(nil), filter)
	} else {
		cypher = repositoryCountCypher
	}
	row, err := graph.RunSingle(ctx, cypher, params)
	if err != nil {
		return 0, fmt.Errorf("repository total: %w", err)
	}
	if row == nil {
		return 0, fmt.Errorf("repository total: count query returned no row")
	}
	raw, ok := row["total"]
	if !ok || raw == nil {
		return 0, fmt.Errorf("repository total: count query omitted total")
	}
	var total int
	switch value := raw.(type) {
	case int:
		total = value
	case int64:
		if value > int64(math.MaxInt) {
			return 0, fmt.Errorf("repository total: count query total exceeds platform integer range")
		}
		total = int(value)
	case float64:
		if value != math.Trunc(value) || value > float64(math.MaxInt) {
			return 0, fmt.Errorf("repository total: count query returned non-integer total")
		}
		total = int(value)
	default:
		return 0, fmt.Errorf("repository total: count query returned unsupported total type %T", raw)
	}
	if total < 0 {
		return 0, fmt.Errorf("repository total: count query returned negative total")
	}
	return total, nil
}

// Repository role summary (#12678): page-scoped signals on full list rows.
const (
	repositoryRoleService    = "service"
	repositoryRoleIaC        = "iac"
	repositoryRoleLibrary    = "library"
	repositoryRoleRepository = "repository"

	// repositoryRoleSummaryIncompleteReason discloses that a role-summary
	// read failed, was truncated, or had no source (no graph, or a content
	// store without RepositoryEntityTypePresenceStore): a row's zero
	// workload_count, empty platforms or infra_families, and the role derived
	// from them may be missing evidence, not a confirmed negative.
	repositoryRoleSummaryIncompleteReason = "repository_role_summary_incomplete"

	// repositoryRolePlatformsPerRepo bounds the distinct platform rows read
	// per page repository.
	repositoryRolePlatformsPerRepo = 16
)

// RepositoryEntityTypePresenceStore is the optional content-store port behind
// infra_families: for each of repoIDs, the subset of entityTypes it holds at
// least one content entity of. A store without it leaves infra_families empty
// and the page discloses repositoryRoleSummaryIncompleteReason.
type RepositoryEntityTypePresenceStore interface {
	RepositoryEntityTypePresence(ctx context.Context, repoIDs, entityTypes []string) (map[string][]string, error)
}

// repositoryRoleWorkloadCountCypher counts each page repository's defined
// workloads: one row per repository that defines any, anchored on the
// Repository ids of the page (at most readmodel.ListMaxLimit keys). The page
// ids are already admitted, and a scoped caller's grant is still applied so
// every scoped graph read carries it.
func repositoryRoleWorkloadCountCypher(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(`
		MATCH (r:Repository)-[:DEFINES]->(w:Workload)
		WHERE r.id IN $repo_ids%s
		RETURN r.id AS repo_id, count(DISTINCT w) AS workload_count
	`, repositoryRoleGrantPredicate(access))
}

// repositoryRolePlatformCypher reads the distinct runtime platform types of
// each page repository's workload instances, the same path the story's
// platform_types read follows, bounded by $limit.
func repositoryRolePlatformCypher(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(`
		MATCH (r:Repository)-[:DEFINES]->(w:Workload)
		WHERE r.id IN $repo_ids%s
		MATCH (w)<-[:INSTANCE_OF]-(i:WorkloadInstance)
		MATCH (i)-[:RUNS_ON]->(p:Platform)
		RETURN DISTINCT r.id AS repo_id, p.type AS platform_type
		ORDER BY repo_id, platform_type
		LIMIT $limit
	`, repositoryRoleGrantPredicate(access))
}

// repositoryRoleGrantPredicate is the scoped caller's grant on r, joined with
// a leading " AND " on the same line (NornicDB v1.3.3 drops an AND that opens
// a line), or "" for an unscoped caller.
func repositoryRoleGrantPredicate(access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	return " AND " + access.GraphCondition("r")
}

// repositoryRoleSummary holds the page-scoped role signals keyed by
// repository id. incomplete is the disclosure bit.
type repositoryRoleSummary struct {
	workloadCounts map[string]int
	platforms      map[string][]string
	entityTypes    map[string][]string
	incomplete     bool
}

// loadRepositoryRoleSummary reads the role signals for the page's repository
// ids: workload counts and platforms from the graph, infrastructure entity
// types from the content store. Each read degrades to incomplete instead of
// failing the page, which stays an otherwise-complete answer.
func loadRepositoryRoleSummary(
	ctx context.Context,
	logger *slog.Logger,
	graph querycontract.GraphQuery,
	content querycontract.ContentStore,
	access querycontract.RepositoryAccessFilter,
	repos []map[string]any,
) repositoryRoleSummary {
	summary := repositoryRoleSummary{
		workloadCounts: map[string]int{},
		platforms:      map[string][]string{},
		entityTypes:    map[string][]string{},
	}
	ids := make([]string, 0, len(repos))
	for _, repo := range repos {
		if id := querycontract.StringVal(repo, "id"); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return summary
	}
	timer := startRepositoryQueryStage(ctx, logger, "repository_list", "", "role_summary")
	graphErr := queryRepositoryRoleGraphSummary(ctx, graph, access, ids, &summary)
	var typesErr error
	store, ok := content.(RepositoryEntityTypePresenceStore)
	if ok {
		summary.entityTypes, typesErr = store.RepositoryEntityTypePresence(ctx, ids, InfrastructureEntityTypes)
	}
	if !ok || typesErr != nil {
		summary.incomplete = true
	}
	if !ok || typesErr != nil || summary.entityTypes == nil {
		summary.entityTypes = map[string][]string{}
	}
	if graphErr != nil {
		summary.incomplete = true
	}
	timer.Done(ctx,
		slog.Int("repo_count", len(ids)),
		slog.Bool("graph_available", graph != nil),
		slog.Bool("graph_error", graphErr != nil),
		slog.Bool("infra_store_available", ok),
		slog.Bool("infra_error", typesErr != nil),
		slog.Bool("incomplete", summary.incomplete),
	)
	return summary
}

// queryRepositoryRoleGraphSummary fills workload counts and platforms. A nil
// graph (content-only path) or a truncated platform read marks the summary
// incomplete; a read error is returned.
func queryRepositoryRoleGraphSummary(ctx context.Context, graph querycontract.GraphQuery, access querycontract.RepositoryAccessFilter, ids []string, summary *repositoryRoleSummary) error {
	if graph == nil {
		summary.incomplete = true
		return nil
	}
	rows, err := graph.Run(ctx, repositoryRoleWorkloadCountCypher(access), access.GraphParams(map[string]any{"repo_ids": ids}))
	if err != nil {
		return fmt.Errorf("repository role workload counts: %w", err)
	}
	for _, row := range rows {
		if id := querycontract.StringVal(row, "repo_id"); id != "" {
			summary.workloadCounts[id] = querycontract.IntVal(row, "workload_count")
		}
	}
	limit := len(ids) * repositoryRolePlatformsPerRepo
	rows, err = graph.Run(ctx, repositoryRolePlatformCypher(access), access.GraphParams(map[string]any{"repo_ids": ids, "limit": limit + 1}))
	if err != nil {
		return fmt.Errorf("repository role platforms: %w", err)
	}
	if len(rows) > limit {
		rows, summary.incomplete = rows[:limit], true
	}
	for _, row := range rows {
		id, platform := querycontract.StringVal(row, "repo_id"), querycontract.StringVal(row, "platform_type")
		if id != "" && platform != "" {
			summary.platforms[id] = append(summary.platforms[id], platform)
		}
	}
	return nil
}

// applyRepositoryRoleSummary writes workload_count, platforms,
// infra_families, and role onto one full list row. platforms and
// infra_families are sorted, unique, non-empty, never nil, and disjoint:
// an infrastructure family already named as a platform is dropped.
func applyRepositoryRoleSummary(repo map[string]any, summary repositoryRoleSummary) {
	id := querycontract.StringVal(repo, "id")
	platforms := sortedUniqueStrings(summary.platforms[id], nil)
	families := make([]string, 0, len(summary.entityTypes[id]))
	for _, entityType := range summary.entityTypes[id] {
		families = append(families, infraFamilyForEntityType(entityType))
	}
	families = sortedUniqueStrings(families, platforms)
	workloads := max(summary.workloadCounts[id], 0)
	repo["workload_count"] = workloads
	repo["platforms"] = platforms
	repo["infra_families"] = families
	repo["role"] = repositoryRole(workloads, families, querycontract.BoolVal(repo, "is_dependency"))
}

// repositoryRole classifies a repository: service when it defines workloads,
// iac when it holds infrastructure entities but no workloads, library when
// other repositories depend on it, repository otherwise.
func repositoryRole(workloadCount int, infraFamilies []string, isDependency bool) string {
	switch {
	case workloadCount > 0:
		return repositoryRoleService
	case len(infraFamilies) > 0:
		return repositoryRoleIaC
	case isDependency:
		return repositoryRoleLibrary
	default:
		return repositoryRoleRepository
	}
}

// sortedUniqueStrings returns the sorted, unique, non-empty values not in
// exclude, as a non-nil slice.
func sortedUniqueStrings(values, exclude []string) []string {
	skip := make(map[string]struct{}, len(values)+len(exclude))
	for _, value := range exclude {
		skip[value] = struct{}{}
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, done := skip[value]; done || value == "" {
			continue
		}
		skip[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
