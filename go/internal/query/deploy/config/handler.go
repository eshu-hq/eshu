// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	listRoute            = "POST /api/v0/deployment-config/query"
	readTimeout          = 10 * time.Second
	queryFailedMessage   = "deployment configuration inventory read failed"
	serviceLookupMessage = "deployment configuration service resolution failed"
)

// Reader serves bounded, metadata-only deployment config pages.
type Reader interface {
	List(ctx context.Context, filter pgdeployconfig.Filter) (pgdeployconfig.Page, error)
}

// Handler serves POST /api/v0/deployment-config/query.
type Handler struct {
	Store       Reader
	Neo4j       querycontract.GraphQuery
	Content     querycontract.ContentStore
	Profile     querycontract.QueryProfile
	Instruments *telemetry.Instruments
}

// Mount registers the deployment configuration inventory route.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/deployment-config/query", h.queryDeploymentConfig)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) queryDeploymentConfig(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryDeploymentConfig, listRoute, Capability)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), Capability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"deployment configuration inventory is unavailable in this profile",
			querycontract.ErrorCodeUnsupportedCapability, Capability,
			h.profile(), querycontract.RequiredProfile(Capability),
		)
		return
	}

	req, err := parseRequest(w, r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context()).WithCanonicalScopeRepositories()
	if access.Empty() {
		h.writeEmptyPage(w, r, req, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()

	filter, skipSQL, handled := h.buildFilter(ctx, w, r, req, access)
	if handled {
		return
	}
	if skipSQL {
		h.writeEmptyPage(w, r, req, querycontract.TruthBasisContentIndex, "no granted repositories matched the requested scope")
		return
	}

	if h.Store == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"deployment configuration store is unavailable",
			querycontract.ErrorCodeBackendUnavailable, Capability,
			h.profile(), querycontract.RequiredProfile(Capability),
		)
		return
	}

	started := time.Now()
	page, err := h.Store.List(ctx, filter)
	querycontract.ObservePG(ctx, time.Since(started))
	h.recordQuery(ctx, started, err)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, queryFailedMessage)
		return
	}

	for i := range page.Items {
		page.Items[i].SourceCache = ""
	}
	h.writePage(w, r, req, page, querycontract.TruthBasisContentIndex, "resolved from guarded deployment configuration entities")
}

func (h *Handler) buildFilter(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	req validatedRequest,
	access querycontract.RepositoryAccessFilter,
) (filter pgdeployconfig.Filter, skipSQL bool, handled bool) {
	filter = pgdeployconfig.Filter{
		ConfigKind: req.configKind,
		Provider:   req.provider,
		JNDIName:   req.jndiName,
		Host:       req.host,
		Limit:      req.limit,
		After:      req.cursor,
	}

	var resolvedRepo string
	if req.repoID != "" {
		id, err := selector.ResolveExactForAccess(ctx, h.Neo4j, h.Content, req.repoID, access)
		if err != nil {
			h.writeSelectorError(w, r, err)
			return filter, false, true
		}
		resolvedRepo = id
	}

	if req.serviceID != "" || req.serviceName != "" {
		if h.Neo4j == nil {
			querycontract.WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"authoritative graph is required for service lookup",
				querycontract.ErrorCodeBackendUnavailable, Capability,
				h.profile(), querycontract.RequiredProfile(Capability),
			)
			return filter, false, true
		}
		serviceRepos, err := h.resolveServiceRepositories(ctx, req.serviceID, req.serviceName, access)
		if err != nil {
			h.writeServiceResolveError(w, r, err)
			return filter, false, true
		}
		if resolvedRepo != "" {
			if slices.Contains(serviceRepos, resolvedRepo) {
				filter.RepoIDs = []string{resolvedRepo}
				return filter, false, false
			}
			return filter, true, false
		}
		if len(serviceRepos) == 0 {
			return filter, true, false
		}
		filter.RepoIDs = serviceRepos
		return filter, false, false
	}

	if resolvedRepo != "" {
		filter.RepoIDs = []string{resolvedRepo}
		return filter, false, false
	}

	if access.Scoped() {
		granted := append([]string(nil), access.RepositorySearchIDs()...)
		sort.Strings(granted)
		if len(granted) == 0 {
			return filter, true, false
		}
		filter.RepoIDs = granted
		return filter, false, false
	}

	filter.AllowAllRepos = true
	return filter, false, false
}

func (h *Handler) writeSelectorError(w http.ResponseWriter, r *http.Request, err error) {
	if tracing.WriteGraphReadError(w, r, err, Capability) {
		return
	}
	if selector.WriteLookupFailure(w, r, err) {
		return
	}
	var notFound selector.NotFoundError
	if errors.As(err, &notFound) {
		querycontract.WriteError(w, http.StatusNotFound, notFound.Error())
		return
	}
	if selector.WriteAmbiguousError(w, r, err, Capability) {
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, selector.LookupFailureMessage)
}

func (h *Handler) writeServiceResolveError(w http.ResponseWriter, r *http.Request, err error) {
	if tracing.WriteGraphReadError(w, r, err, Capability) {
		return
	}
	if querycontract.WriteWorkloadSelectorOverflow(w, err) {
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, serviceLookupMessage)
}

func (h *Handler) writeEmptyPage(
	w http.ResponseWriter,
	r *http.Request,
	req validatedRequest,
	basis querycontract.TruthBasis,
	reason string,
) {
	h.writePage(w, r, req, pgdeployconfig.Page{Items: []pgdeployconfig.Item{}}, basis, reason)
}

func (h *Handler) writePage(
	w http.ResponseWriter,
	r *http.Request,
	req validatedRequest,
	page pgdeployconfig.Page,
	basis querycontract.TruthBasis,
	reason string,
) {
	items := page.Items
	if items == nil {
		items = []pgdeployconfig.Item{}
	}
	body := map[string]any{
		"items":     items,
		"count":     len(items),
		"limit":     req.limit,
		"truncated": page.Truncated,
		"filters":   req.filtersEcho(),
	}
	var nextArgs map[string]any
	if next := encodeCursor(page.NextCursor); next != "" {
		body["next_cursor"] = next
		nextArgs = map[string]any{"cursor": next}
	}
	if basis == querycontract.TruthBasisNoBackendRead {
		body["pagination"] = pagination.CursorExact(0, req.limit, 0, req.cursor != nil, false, nil, "")
	} else {
		body["pagination"] = pagination.CursorLowerBound(len(items), req.limit, req.cursor != nil, page.Truncated, nextArgs, "")
	}
	querycontract.WriteSuccess(
		w, r, http.StatusOK, body,
		querycontract.BuildTruthEnvelope(h.profile(), Capability, basis, reason),
	)
}
