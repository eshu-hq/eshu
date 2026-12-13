// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"net/http"
	"sort"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	readTimeout    = 10 * time.Second
	providersRoute = "GET /api/v0/terraform/providers"
	modulesRoute   = "GET /api/v0/terraform/modules"

	providersReadFailedMessage     = "terraform provider catalog read failed"
	providersExcludedFailedMessage = "terraform provider comparison exclusion read failed"
	modulesReadFailedMessage       = "terraform module catalog read failed"
	modulesExcludedFailedMessage   = "terraform module comparison exclusion read failed"
)

// Store is the narrow read-only storage port behind the Terraform catalog HTTP
// endpoints.
type Store interface {
	ListProviders(ctx context.Context, filter terraformcatalog.ProviderFilter) (terraformcatalog.ProviderPage, error)
	CountExcludedProviders(ctx context.Context, filter terraformcatalog.ProviderFilter) (terraformcatalog.ExcludedSummary, error)
	ListModules(ctx context.Context, filter terraformcatalog.ModuleFilter) (terraformcatalog.ModulePage, error)
	CountExcludedModules(ctx context.Context, filter terraformcatalog.ModuleFilter) (terraformcatalog.ExcludedSummary, error)
	ListModuleConsumerCounts(ctx context.Context, normalizedSources []string, filter terraformcatalog.ModuleFilter) (map[string]int, error)
	ListActiveUsesModuleRelationships(ctx context.Context, sourceRepoIDs []string) ([]terraformcatalog.ModuleRelationshipEdge, error)
}

// NewPostgresStoreWithReadStore constructs the read-only PostgreSQL adapter
// when reader is non-nil, returning nil when PostgreSQL is unavailable so the
// handler answers 503 cleanly.
func NewPostgresStoreWithReadStore(reader db.ReadStore) Store {
	if reader == nil {
		return nil
	}
	return terraformcatalog.NewReader(reader)
}

// Handler serves GET /api/v0/terraform/providers and
// GET /api/v0/terraform/modules.
type Handler struct {
	Store       Store
	Profile     querycontract.QueryProfile
	Instruments *telemetry.Instruments
}

// Mount registers both Terraform catalog routes on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/terraform/providers", h.listProviders)
	mux.HandleFunc("GET /api/v0/terraform/modules", h.listModules)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

func (h *Handler) listProviders(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryTerraformProviders, providersRoute, ProvidersCapability)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ProvidersCapability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"terraform provider catalog requires reducer-projected declarations",
			querycontract.ErrorCodeUnsupportedCapability, ProvidersCapability,
			h.profile(), querycontract.RequiredProfile(ProvidersCapability),
		)
		return
	}

	req, err := parseProviderRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeProvidersPage(w, r, req, terraformcatalog.ProviderPage{}, "",
			terraformcatalog.ExcludedSummary{BySpecKind: map[string]int{}},
			querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		return
	}
	if h.Store == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"terraform provider catalog store is unavailable",
			querycontract.ErrorCodeBackendUnavailable, ProvidersCapability,
			h.profile(), querycontract.RequiredProfile(ProvidersCapability),
		)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()

	filter := terraformcatalog.ProviderFilter{
		ProviderSource: req.providerSource,
		RepoID:         req.repoID,
		SourceKind:     req.sourceKind,
		VersionBounds:  req.bounds,
		GroupBy:        req.groupBy,
		Limit:          req.limit,
		Cursor:         req.cursor,
		Scoped:         access.Scoped(),
	}
	if filter.Scoped {
		filter.AllowedRepoIDs = access.GrantedRepositoryIDs()
		filter.AllowedScopeIDs = access.GrantedScopeIDs()
	}

	started := time.Now()
	page, err := h.Store.ListProviders(ctx, filter)
	h.recordQueryDuration(ctx, "list_providers", started, err)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providersReadFailedMessage)
		return
	}

	excluded := terraformcatalog.ExcludedSummary{BySpecKind: map[string]int{}}
	if req.compares() {
		exStarted := time.Now()
		excluded, err = h.Store.CountExcludedProviders(ctx, filter)
		h.recordQueryDuration(ctx, "excluded_providers", exStarted, err)
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providersExcludedFailedMessage)
			return
		}
	}

	nextCursor, err := encodeProviderCursor(page.NextCursor, req.groupBy)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, providersReadFailedMessage)
		return
	}

	h.writeProvidersPage(w, r, req, page, nextCursor, excluded,
		querycontract.TruthBasisSemanticFacts,
		"resolved from active-generation terraform_provider_declarations projected by terraform_catalog_projection; ranges and unresolved specs are excluded from version comparisons and named in partial_reasons")
}

func (h *Handler) listModules(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryTerraformModules, modulesRoute, ModulesCapability)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ModulesCapability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"terraform module catalog requires reducer-projected declarations",
			querycontract.ErrorCodeUnsupportedCapability, ModulesCapability,
			h.profile(), querycontract.RequiredProfile(ModulesCapability),
		)
		return
	}

	req, err := parseModuleRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeModulesPage(w, r, req, terraformcatalog.ModulePage{}, "",
			terraformcatalog.ExcludedSummary{BySpecKind: map[string]int{}}, nil,
			querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		return
	}
	if h.Store == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"terraform module catalog store is unavailable",
			querycontract.ErrorCodeBackendUnavailable, ModulesCapability,
			h.profile(), querycontract.RequiredProfile(ModulesCapability),
		)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()

	filter := terraformcatalog.ModuleFilter{
		Source:        req.source,
		SourceKind:    req.sourceKind,
		VersionBounds: req.bounds,
		RepoID:        req.repoID,
		GroupBy:       req.groupBy,
		Limit:         req.limit,
		Cursor:        req.cursor,
		Scoped:        access.Scoped(),
	}
	if filter.Scoped {
		filter.AllowedRepoIDs = access.GrantedRepositoryIDs()
		filter.AllowedScopeIDs = access.GrantedScopeIDs()
	}

	started := time.Now()
	page, err := h.Store.ListModules(ctx, filter)
	h.recordQueryDuration(ctx, "list_modules", started, err)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, modulesReadFailedMessage)
		return
	}

	excluded := terraformcatalog.ExcludedSummary{BySpecKind: map[string]int{}}
	if req.compares() {
		exStarted := time.Now()
		excluded, err = h.Store.CountExcludedModules(ctx, filter)
		h.recordQueryDuration(ctx, "excluded_modules", exStarted, err)
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, modulesExcludedFailedMessage)
			return
		}
	}

	degraded := h.enrichModulesPage(ctx, &page, filter, access)

	nextCursor, err := encodeModuleCursor(page.NextCursor, req.groupBy)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, modulesReadFailedMessage)
		return
	}

	h.writeModulesPage(w, r, req, page, nextCursor, excluded, degraded,
		querycontract.TruthBasisSemanticFacts,
		"resolved from active-generation terraform_module_declarations joined with active USES_MODULE resolved_relationships; ranges and unresolved specs are excluded from version comparisons and named in partial_reasons")
}

func (h *Handler) enrichModulesPage(
	ctx context.Context,
	page *terraformcatalog.ModulePage,
	filter terraformcatalog.ModuleFilter,
	access querycontract.RepositoryAccessFilter,
) []string {
	var degraded []string
	if len(page.Rows) > 0 {
		sources := distinctModuleSources(page.Rows)
		countStarted := time.Now()
		counts, err := h.Store.ListModuleConsumerCounts(ctx, sources, filter)
		h.recordQueryDuration(ctx, "module_consumer_counts", countStarted, err)
		if err == nil {
			for i := range page.Rows {
				page.Rows[i].ConsumerCount = counts[page.Rows[i].NormalizedSource]
			}
		} else {
			degraded = append(degraded, "terraform_module_consumer_counts_unavailable")
		}
	}

	repos := distinctModuleRepos(page)
	if len(repos) > 0 {
		relStarted := time.Now()
		edges, err := h.Store.ListActiveUsesModuleRelationships(ctx, repos)
		h.recordQueryDuration(ctx, "module_relationships", relStarted, err)
		if err != nil {
			degraded = append(degraded, "terraform_module_relationships_unavailable")
			return degraded
		}
		idx := buildResolvedModuleIndex(edges, access)
		for i := range page.Rows {
			page.Rows[i].ResolvedRepoID = idx.resolveRow(page.Rows[i])
		}
		for i := range page.Groups {
			page.Groups[i].ResolvedRepoID = idx.resolveGroup(page.Groups[i].RepoID, page.Groups[i].NormalizedSource)
		}
	}
	return degraded
}

func distinctModuleSources(rows []terraformcatalog.ModuleDeclarationRow) []string {
	seen := make(map[string]struct{}, len(rows))
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.NormalizedSource == "" {
			continue
		}
		if _, dup := seen[r.NormalizedSource]; dup {
			continue
		}
		seen[r.NormalizedSource] = struct{}{}
		out = append(out, r.NormalizedSource)
	}
	return out
}

func distinctModuleRepos(page *terraformcatalog.ModulePage) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(id string) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, r := range page.Rows {
		add(r.RepoID)
	}
	for _, g := range page.Groups {
		add(g.RepoID)
		for _, consumerRepo := range g.ConsumerRepoIDs {
			add(consumerRepo)
		}
	}
	return out
}

func (h *Handler) recordQueryDuration(ctx context.Context, operation string, started time.Time, err error) {
	if h.Instruments == nil || h.Instruments.TerraformCatalogQueryDuration == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	h.Instruments.TerraformCatalogQueryDuration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
		attribute.String("operation", operation),
		telemetry.AttrOutcome(outcome),
	))
}

func (h *Handler) writeProvidersPage(
	w http.ResponseWriter,
	r *http.Request,
	req providerRequest,
	page terraformcatalog.ProviderPage,
	nextCursor string,
	excluded terraformcatalog.ExcludedSummary,
	basis querycontract.TruthBasis,
	reason string,
) {
	rows := page.Rows
	if rows == nil {
		rows = []terraformcatalog.ProviderDeclarationRow{}
	}
	groups := page.Groups
	if groups == nil {
		groups = []terraformcatalog.ProviderGroupRow{}
	}
	if excluded.BySpecKind == nil {
		excluded.BySpecKind = map[string]int{}
	}
	reasons := excludedReasons("terraform_provider", excluded)
	count := len(rows)
	if req.groupBy != terraformcatalog.GroupByNone {
		count = len(groups)
	}
	body := map[string]any{
		"providers":                rows,
		"groups":                   groups,
		"group_by":                 req.groupBy,
		"count":                    count,
		"limit":                    req.limit,
		"truncated":                page.Truncated,
		"filters":                  req.echo(),
		"excluded_from_comparison": excluded,
		"partial_reasons":          reasons,
	}
	var nextArgs map[string]any
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	if basis == querycontract.TruthBasisNoBackendRead {
		body["pagination"] = pagination.CursorExact(0, req.limit, 0, req.cursor != nil, false, nil, "")
	} else {
		body["pagination"] = pagination.CursorLowerBound(count, req.limit, req.cursor != nil, page.Truncated, nextArgs, "")
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body,
		querycontract.BuildTruthEnvelope(h.profile(), ProvidersCapability, basis, reason))
}

func (h *Handler) writeModulesPage(
	w http.ResponseWriter,
	r *http.Request,
	req moduleRequest,
	page terraformcatalog.ModulePage,
	nextCursor string,
	excluded terraformcatalog.ExcludedSummary,
	degraded []string,
	basis querycontract.TruthBasis,
	reason string,
) {
	rows := page.Rows
	if rows == nil {
		rows = []terraformcatalog.ModuleDeclarationRow{}
	}
	groups := page.Groups
	if groups == nil {
		groups = []terraformcatalog.ModuleGroupRow{}
	}
	if excluded.BySpecKind == nil {
		excluded.BySpecKind = map[string]int{}
	}
	reasons := append(excludedReasons("terraform_module", excluded), degraded...)
	sort.Strings(reasons)
	count := len(rows)
	if req.groupBy != terraformcatalog.GroupByNone {
		count = len(groups)
	}
	body := map[string]any{
		"modules":                  rows,
		"groups":                   groups,
		"group_by":                 req.groupBy,
		"count":                    count,
		"limit":                    req.limit,
		"truncated":                page.Truncated,
		"filters":                  req.echo(),
		"excluded_from_comparison": excluded,
		"partial_reasons":          reasons,
	}
	var nextArgs map[string]any
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	if basis == querycontract.TruthBasisNoBackendRead {
		body["pagination"] = pagination.CursorExact(0, req.limit, 0, req.cursor != nil, false, nil, "")
	} else {
		body["pagination"] = pagination.CursorLowerBound(count, req.limit, req.cursor != nil, page.Truncated, nextArgs, "")
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body,
		querycontract.BuildTruthEnvelope(h.profile(), ModulesCapability, basis, reason))
}

func excludedReasons(prefix string, excluded terraformcatalog.ExcludedSummary) []string {
	reasons := make([]string, 0, len(excluded.BySpecKind))
	for specKind, n := range excluded.BySpecKind {
		if n <= 0 {
			continue
		}
		reasons = append(reasons, prefix+"_"+specKind+"_specs_excluded")
	}
	sort.Strings(reasons)
	return reasons
}
