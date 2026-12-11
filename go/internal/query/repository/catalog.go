// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/workloadid"
)

const (
	catalogCapability   = "platform_impact.catalog"
	defaultCatalogLimit = 2000
	maxCatalogLimit     = 5000
)

type catalogResponse struct {
	Repositories       []catalogRepository `json:"repositories"`
	Workloads          []catalogWorkload   `json:"workloads"`
	Services           []catalogWorkload   `json:"services"`
	Counts             map[string]int      `json:"counts"`
	Count              int                 `json:"count"`
	Limit              int                 `json:"limit"`
	Truncated          bool                `json:"truncated"`
	WorkloadsTruncated bool                `json:"workloads_truncated"`
	Limitations        []string            `json:"limitations,omitempty"`
}

type catalogRepository struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Path         string `json:"path,omitempty"`
	LocalPath    string `json:"local_path,omitempty"`
	RemoteURL    string `json:"remote_url,omitempty"`
	RepoSlug     string `json:"repo_slug,omitempty"`
	HasRemote    bool   `json:"has_remote"`
	IsDependency bool   `json:"is_dependency,omitempty"`
}

type catalogWorkload struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	RepoID          string   `json:"repo_id,omitempty"`
	RepoName        string   `json:"repo_name,omitempty"`
	OwnershipStatus string   `json:"ownership_status,omitempty"`
	Environments    []string `json:"environments,omitempty"`
	InstanceCount   int      `json:"instance_count"`
	// SameNameSiblings counts SAME_NAME siblings admitted by the caller
	// grant (Decision D2, #5385). Always present so a scoped caller can
	// assert the zero it must see for a cross-tenant coincidence.
	SameNameSiblings      int    `json:"same_name_siblings"`
	MaterializationStatus string `json:"materialization_status,omitempty"`
	// Tier, Category, Domain, and Language are declared in service-catalog
	// manifests (Backstage, Cortex, OpsLevel) and joined from reducer-owned
	// correlation facts when ServiceCatalogCorrelations is wired. Empty when
	// no correlated manifest is found for this workload or repository.
	Tier     string `json:"tier,omitempty"`
	Category string `json:"category,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Language string `json:"language,omitempty"`
}

type catalogWorkloadIdentityStore interface {
	ListWorkloadIdentities(ctx context.Context, limit int) ([]repository.CatalogWorkloadIdentityEntry, bool, error)
}

// repository.CatalogWorkloadIdentityEntry is a repository read-model workload handle. It
// is an alias onto querycontract so the shared querycontract.ContentStore double can name it
// from outside this package (#6060).
type CatalogWorkloadIdentityEntry = repository.CatalogWorkloadIdentityEntry

// listCatalog returns bounded entity handles for the console catalog.
// ListCatalog lists the workload catalog. It forwards to listCatalog; exported for
// #6060 so the cross-family graph-read sweep tests in package query can name
// it from outside this package.
func (h *Handler) ListCatalog(w http.ResponseWriter, r *http.Request) {
	h.listCatalog(w, r)
}

func (h *Handler) listCatalog(w http.ResponseWriter, r *http.Request) {
	limit := catalogLimitFromRequest(r)
	response := catalogResponse{
		Repositories: []catalogRepository{},
		Workloads:    []catalogWorkload{},
		Services:     []catalogWorkload{},
		Limit:        limit,
		Counts:       map[string]int{},
	}

	if h == nil {
		response.finish()
		querycontract.WriteSuccess(w, r, http.StatusOK, response, catalogTruth(querycontract.ProfileProduction, querycontract.TruthBasisHybrid))
		return
	}

	var err error
	if h.Neo4j == nil {
		response.Repositories, response.Truncated, err = h.listCatalogRepositoriesFromContent(r.Context(), limit)
		if err != nil {
			writeReadFailure(w, r, err, catalogCapability, catalogContentRepositoriesFailedMessage)
			return
		}
		response.Repositories = filterCatalogRepositoriesForAccess(r.Context(), response.Repositories)
		response.Limitations = append(response.Limitations, "workload and service catalog rows require an authoritative graph backend")
		response.finish()
		querycontract.WriteSuccess(w, r, http.StatusOK, response, catalogTruth(h.profile(), querycontract.TruthBasisContentIndex))
		return
	}

	var dependencyDegraded bool
	response.Repositories, response.Truncated, dependencyDegraded, err = h.listCatalogRepositoriesFromGraph(r.Context(), limit)
	if err != nil {
		writeReadFailure(w, r, err, catalogCapability, catalogRepositoriesFailedMessage)
		return
	}
	response.Repositories = filterCatalogRepositoriesForAccess(r.Context(), response.Repositories)
	if dependencyDegraded {
		// See logRepositoryDependencyEdgesDegradation's doc comment: the
		// dependency-edge pre-pass failed or was truncated, so is_dependency
		// on this response may be incomplete rather than a confirmed
		// negative. Disclose via Limitations ONLY -- catalog-workload-
		// selection.md defines Truncated as "true when any catalog
		// collection is partial", and no collection here is partial (the
		// repository/workload rows returned are complete); is_dependency
		// is an auxiliary marker on complete rows, not a partial collection
		// (#6786 review F1).
		response.Limitations = append(response.Limitations, repositoryDependencyEdgesDegradedReason)
	}
	response.Workloads, response.WorkloadsTruncated, err = h.listCatalogWorkloads(r.Context(), limit)
	if err != nil {
		writeReadFailure(w, r, err, catalogCapability, catalogWorkloadsFailedMessage)
		return
	}
	response.Truncated = response.Truncated || response.WorkloadsTruncated
	// Enrich workloads with tier, category, domain, and language from
	// service-catalog correlation facts. The lookup is bounded to the repo IDs
	// assembled above; a nil store or empty id set is a no-op so the response
	// degrades gracefully when Postgres is unavailable.
	response.Workloads = h.enrichCatalogWorkloadsFromCorrelations(r.Context(), response.Workloads)
	response.Services = serviceCatalogRows(response.Workloads)
	response.finish()

	querycontract.WriteSuccess(w, r, http.StatusOK, response, catalogTruth(h.profile(), querycontract.TruthBasisAuthoritativeGraph))
}

func (h *Handler) listCatalogRepositoriesFromContent(
	ctx context.Context,
	limit int,
) ([]catalogRepository, bool, error) {
	repositories, err := h.listRepositoriesFromContent(ctx)
	if err != nil {
		return nil, false, err
	}
	truncated := len(repositories) > limit
	if truncated {
		repositories = repositories[:limit]
	}
	rows := make([]catalogRepository, 0, len(repositories))
	for _, repository := range repositories {
		rows = append(rows, catalogRepositoryFromRow(repository, querycontract.BoolVal(repository, "is_dependency")))
	}
	return rows, truncated, nil
}

func (h *Handler) listCatalogWorkloads(
	ctx context.Context,
	limit int,
) ([]catalogWorkload, bool, error) {
	graphWorkloads, graphTruncated, err := h.listCatalogWorkloadsFromGraph(ctx, limit)
	if err != nil {
		return nil, false, err
	}
	identityWorkloads, identityTruncated, err := h.listCatalogWorkloadIdentitiesFromContent(ctx, limit)
	if err != nil {
		return nil, false, err
	}
	merged, mergeTruncated := mergeCatalogWorkloads(graphWorkloads, identityWorkloads, limit)
	merged = filterCatalogWorkloadsForAccess(ctx, merged)
	merged = normalizeCatalogWorkloads(merged)
	return merged, graphTruncated || identityTruncated || mergeTruncated, nil
}

// filterCatalogWorkloadsForAccess drops workload rows whose owning
// repository the caller may not see. Unscoped callers (shared/admin/local,
// including the golden-corpus gate) keep the full listing; a scoped caller
// sees only granted repositories, so a same-named workload in another
// tenant never appears here (#5385 T1). Rows with no owning repository
// fail closed under a scoped caller.
func filterCatalogWorkloadsForAccess(
	ctx context.Context,
	workloads []catalogWorkload,
) []catalogWorkload {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if !access.Scoped() {
		return workloads
	}
	kept := make([]catalogWorkload, 0, len(workloads))
	for _, workload := range workloads {
		if access.AllowsRepositoryID(workload.RepoID) {
			kept = append(kept, workload)
		}
	}
	return kept
}

// normalizeCatalogWorkloads tags ownership_status and drops repo-less ghost shells (no runtime evidence) and legacy rows shadowed by an owned same-named row in the admitted set; runtime-backed orphans stay unlinked.
func normalizeCatalogWorkloads(workloads []catalogWorkload) []catalogWorkload {
	ownedNames := make(map[string]struct{}, len(workloads))
	for _, w := range workloads {
		if strings.TrimSpace(w.RepoID) != "" {
			ownedNames[strings.ToLower(strings.TrimSpace(w.Name))] = struct{}{}
		}
	}
	kept := make([]catalogWorkload, 0, len(workloads))
	for _, w := range workloads {
		if strings.TrimSpace(w.RepoID) != "" {
			w.OwnershipStatus = "owned"
		} else if w.InstanceCount == 0 && len(w.Environments) == 0 {
			continue
		} else if _, shadowed := ownedNames[strings.ToLower(strings.TrimSpace(w.Name))]; shadowed {
			continue
		} else {
			w.OwnershipStatus = "unlinked"
		}
		kept = append(kept, w)
	}
	return kept
}

// filterCatalogRepositoriesForAccess drops repository rows outside the
// caller grant, mirroring filterCatalogWorkloadsForAccess so no ungranted
// repo_id survives anywhere in the /catalog body.
func filterCatalogRepositoriesForAccess(
	ctx context.Context,
	repositories []catalogRepository,
) []catalogRepository {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if !access.Scoped() {
		return repositories
	}
	kept := make([]catalogRepository, 0, len(repositories))
	for _, repository := range repositories {
		if access.AllowsRepositoryID(repository.ID) {
			kept = append(kept, repository)
		}
	}
	return kept
}

func (h *Handler) listCatalogWorkloadsFromGraph(
	ctx context.Context,
	limit int,
) ([]catalogWorkload, bool, error) {
	return h.assembleCatalogWorkloadsFromGraph(ctx, limit)
}

func (h *Handler) listCatalogWorkloadIdentitiesFromContent(
	ctx context.Context,
	limit int,
) ([]catalogWorkload, bool, error) {
	store, ok := h.Content.(catalogWorkloadIdentityStore)
	if !ok {
		return nil, false, nil
	}
	identities, truncated, err := store.ListWorkloadIdentities(ctx, limit)
	if err != nil {
		return nil, false, err
	}
	workloads := make([]catalogWorkload, 0, len(identities))
	for _, identity := range identities {
		// The id is synthesized from (repo_id, name) through the same
		// workloadid constructor the graph write path uses, so an
		// identity-only row carries the scoped id its materialized sibling
		// would (#5385). Hand-built "workload:"+name strings are what let
		// two repositories' same-named workloads share one id.
		name := workloadid.StripWorkloadHandlePrefix(identity.Name)
		if name == "" || strings.TrimSpace(identity.RepoID) == "" {
			continue
		}
		id := workloadid.NewWorkloadID(identity.RepoID, name).String()
		if id == "" {
			// A colon-bearing name mints no scoped id; serving the row
			// with an empty id would hand clients an identifier that
			// matches no node (#5385).
			continue
		}
		workloads = append(workloads, catalogWorkload{
			ID:                    id,
			Name:                  name,
			Kind:                  "service",
			RepoID:                identity.RepoID,
			RepoName:              identity.RepoName,
			MaterializationStatus: "identity_only",
		})
	}
	return workloads, truncated, nil
}

// enrichCatalogWorkloadsFromCorrelations joins service-catalog correlation facts
// onto the assembled workload set. It collects the non-empty repo IDs from
// workloads, issues a single bounded Postgres query filtered to those IDs via
// AllowedRepositoryIDs, then stamps Tier/Category/Domain on each
// workload whose repo has a correlated manifest. The lookup is capped at
// querycontract.ServiceCatalogCorrelationMaxLimit to stay within the
// few-seconds SLA; extra workloads beyond that cap keep their zero values.
// Failures are swallowed so the catalog endpoint never errors on a missing
// or unavailable store.
func (h *Handler) enrichCatalogWorkloadsFromCorrelations(
	ctx context.Context,
	workloads []catalogWorkload,
) []catalogWorkload {
	if h.ServiceCatalogCorrelations == nil || len(workloads) == 0 {
		return workloads
	}

	// Collect unique non-empty repo IDs for the bounded Postgres predicate.
	repoIDs := make([]string, 0, len(workloads))
	seen := make(map[string]struct{}, len(workloads))
	for _, w := range workloads {
		if w.RepoID != "" {
			if _, ok := seen[w.RepoID]; !ok {
				seen[w.RepoID] = struct{}{}
				repoIDs = append(repoIDs, w.RepoID)
			}
		}
	}
	if len(repoIDs) == 0 {
		return workloads
	}

	rows, err := h.ServiceCatalogCorrelations.ListServiceCatalogCorrelations(ctx, querycontract.ServiceCatalogCorrelationFilter{
		AllowedRepositoryIDs: repoIDs,
		Limit:                querycontract.ServiceCatalogCorrelationMaxLimit,
	})
	if err != nil {
		// Non-fatal: catalog still returns graph data; enrichment is best-effort.
		return workloads
	}

	// Index correlations by repository_id for O(1) join. When multiple
	// correlations exist for the same repo, first-wins preserves the
	// highest-confidence declaration (facts are ordered by fact_id ASC which
	// corresponds to insertion time).
	byRepo := make(map[string]querycontract.ServiceCatalogCorrelationRow, len(rows))
	for _, row := range rows {
		if row.RepositoryID != "" {
			if _, exists := byRepo[row.RepositoryID]; !exists {
				byRepo[row.RepositoryID] = row
			}
		}
	}

	// Stamp matching enrichment fields onto each workload.
	for i, w := range workloads {
		corr, ok := byRepo[w.RepoID]
		if !ok {
			continue
		}
		workloads[i].Tier = corr.Tier
		// EntityType carries the service-catalog category (e.g. "service",
		// "library", "website") as declared in the manifest.
		workloads[i].Category = corr.EntityType
		// OwnerRef carries the team/domain owner slug from the manifest; it
		// doubles as a domain label for the catalog view.
		workloads[i].Domain = corr.OwnerRef
	}
	return workloads
}

func (r *catalogResponse) finish() {
	r.Counts = map[string]int{
		"repositories": len(r.Repositories),
		"workloads":    len(r.Workloads),
		"services":     len(r.Services),
	}
	r.Count = len(r.Repositories) + len(r.Workloads)
}

func mergeCatalogWorkloads(
	graphWorkloads []catalogWorkload,
	identityWorkloads []catalogWorkload,
	limit int,
) ([]catalogWorkload, bool) {
	seen := make(map[string]struct{}, len(graphWorkloads))
	merged := make([]catalogWorkload, 0, len(graphWorkloads)+len(identityWorkloads))
	for _, workload := range graphWorkloads {
		seen[catalogWorkloadKey(workload)] = struct{}{}
		merged = append(merged, workload)
	}
	for _, workload := range identityWorkloads {
		key := catalogWorkloadKey(workload)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, workload)
	}
	if len(merged) <= limit {
		return merged, false
	}
	return merged[:limit], true
}

// catalogWorkloadKey keys the graph/identity merge by (repo_id, name), not
// by name alone: after the re-key two repositories can own same-named
// workloads, and a name-only key merges those split siblings back into one
// row (#5385). The same pair from both sources still dedupes.
func catalogWorkloadKey(workload catalogWorkload) string {
	name := workload.Name
	if name == "" {
		// The id is scoped post-flip (workload:<repo_id>:<name>), so the
		// bare name is the last segment: stripping one prefix would leave
		// <repo_id>:<name> and the nameless twin would key differently
		// from its named twin (#5385 T4 review).
		name = workload.ID[strings.LastIndex(workload.ID, ":")+1:]
	}
	return strings.ToLower(workload.RepoID) + "\x00" + strings.ToLower(name)
}

func serviceCatalogRows(workloads []catalogWorkload) []catalogWorkload {
	services := make([]catalogWorkload, 0)
	for _, workload := range workloads {
		if normalizedCatalogWorkloadKind(workload.Kind) != "service" {
			continue
		}
		services = append(services, workload)
	}
	return services
}

func catalogLimitFromRequest(r *http.Request) int {
	limit := querycontract.QueryParamInt(r, "limit", defaultCatalogLimit)
	if limit <= 0 {
		return defaultCatalogLimit
	}
	if limit > maxCatalogLimit {
		return maxCatalogLimit
	}
	return limit
}

func catalogTruth(profile querycontract.QueryProfile, basis querycontract.TruthBasis) *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(
		profile,
		catalogCapability,
		basis,
		"resolved from bounded repository and workload catalog handles",
	)
}

func trimCatalogRows(rows []map[string]any, limit int) ([]map[string]any, bool) {
	if len(rows) <= limit {
		return rows, false
	}
	return rows[:limit], true
}

func normalizedCatalogWorkloadKind(kind string) string {
	normalized := strings.TrimSpace(strings.ToLower(kind))
	if normalized == "" {
		return "workload"
	}
	return normalized
}

// mergeCatalogEnvironments unions a workload's environment evidence from
// WorkloadInstance.environment and TARGETS_ENVIRONMENT deployment evidence into
// a deduplicated, deterministically ordered set. Both sources are derived from
// graph edges, so a workload that materializes no WorkloadInstance still
// reports the environments resolved through its repository's deployment
// evidence. An empty result means no environment edge exists; it is never
// fabricated from names.
func mergeCatalogEnvironments(sources ...[]string) []string {
	seen := make(map[string]struct{})
	merged := make([]string, 0)
	for _, source := range sources {
		for _, value := range source {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			if _, exists := seen[trimmed]; exists {
				continue
			}
			seen[trimmed] = struct{}{}
			merged = append(merged, trimmed)
		}
	}
	sort.Strings(merged)
	return merged
}
