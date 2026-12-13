// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const deployedInfrastructureRoute = "/api/v0/repositories/{repo_id}/deployed-infrastructure"

// Handler serves GET /api/v0/repositories/{repo_id}/deployed-infrastructure.
type Handler struct {
	Neo4j   querycontract.GraphQuery
	Content querycontract.ContentStore
	Profile querycontract.QueryProfile
	Logger  *slog.Logger
	// LiveKubernetes attaches the bounded live Kubernetes objects the
	// repository deploys as the live_kubernetes section. The zero value
	// reports status unavailable.
	LiveKubernetes k8squery.LiveEnricher
	// Observability attaches bounded dashboards, alert rules, firing counts,
	// and OBSERVED_CALLS as the observability section. The zero value reports
	// status unavailable.
	Observability obsassets.ObservabilityEnricher
	// IncidentFleet attaches bounded PagerDuty and incident context as the
	// incidents section. The zero value reports status unavailable.
	IncidentFleet incident.FleetEnricher
}

// Mount registers GET /api/v0/repositories/{repo_id}/deployed-infrastructure on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/repositories/{repo_id}/deployed-infrastructure", h.GetRepositoryDeployedInfrastructure)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

// GetRepositoryDeployedInfrastructure handles GET /api/v0/repositories/{repo_id}/deployed-infrastructure.
func (h *Handler) GetRepositoryDeployedInfrastructure(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		tracing.HandlerTracer(),
		r,
		telemetry.SpanQueryRepositoryDeployedInfrastructure,
		deployedInfrastructureRoute,
		Capability,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordQueryDuration(r.Context(), start, outcome)
		recordQueryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if !querycontract.RequireContextOverview(w, r, h.profile(), "repository deployed infrastructure trace requires authoritative graph truth") {
		finishErr("unsupported_capability")
		return
	}

	repoSelector := querycontract.PathParam(r, "repo_id")
	if repoSelector == "" {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, "repo_id is required")
		return
	}

	filter, ok := parseFilter(w, r)
	if !ok {
		finishErr("invalid_request")
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		finishErr("not_found")
		querycontract.WriteError(w, http.StatusNotFound, selector.NotFoundError{Selector: repoSelector}.Error())
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	repoID, ok := selector.ResolveForRequestWithAccess(
		w, r, h.Neo4j, h.Content, repoSelector, access, Capability,
	)
	if !ok {
		finishErr("not_found")
		return
	}

	if filter.HasCursor && filter.Cursor != nil {
		if filter.Cursor.RepoID != repoID || filter.Cursor.FilterDigest != filter.digest(repoID) {
			finishErr("invalid_request")
			querycontract.WriteError(w, http.StatusBadRequest, errBadCursor.Error())
			return
		}
	}

	repoRow, err := h.Neo4j.RunSingle(r.Context(), RepoLookupCypher, map[string]any{"repo_id": repoID})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "repository lookup failed")
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			finishErr("backend_unavailable")
			return
		}
		finishErr("query_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "repository deployed infrastructure lookup failed")
		return
	}
	if repoRow == nil {
		finishErr("not_found")
		querycontract.WriteError(w, http.StatusNotFound, "repository not found")
		return
	}
	repoRef := RepoRef{
		ID:   querycontract.FirstNonEmptyString(querycontract.StringVal(repoRow, "id"), repoID),
		Name: querycontract.StringVal(repoRow, "name"),
	}

	result, err := collectDeployedInfrastructure(r.Context(), h.Neo4j, repoRef, filter, access)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "deployed infrastructure query failed")
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			finishErr("backend_unavailable")
			return
		}
		finishErr("query_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "repository deployed infrastructure query failed")
		return
	}

	payload, omissions := h.assembleDeployedInfraPayload(r.Context(), span, result, filter, access)

	span.SetAttributes(
		attribute.Bool("eshu.scoped", access.Scoped()),
		attribute.Bool("eshu.include_dns", filter.IncludeDNS),
		attribute.Bool("eshu.include_security_findings", filter.IncludeSecurityFindings),
		attribute.Int("eshu.items_returned", len(result.Items)),
	)
	recordQueryDuration(r.Context(), start, "ok")
	if span.SpanContext().IsValid() {
		span.AddEvent("deployed_infrastructure.served", trace.WithAttributes(attribute.Int("items", len(result.Items))))
	}

	truth := querycontract.BuildTruthEnvelope(h.profile(), Capability, querycontract.TruthBasisAuthoritativeGraph, "traced repository deployed infrastructure from live graph provenance")
	if len(omissions) > 0 {
		truth.Omissions = omissions
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, payload, truth)
}

func (h *Handler) assembleDeployedInfraPayload(
	ctx context.Context,
	span trace.Span,
	result TraceResult,
	filter Filter,
	access querycontract.RepositoryAccessFilter,
) (map[string]any, []querycontract.TruthOmission) {
	payload := map[string]any{
		"repository_id":   result.Repo.ID,
		"repository_name": result.Repo.Name,
		"items":           result.Items,
		"summary":         result.Summary,
		"filters": map[string]any{
			"provider":                  filter.Provider,
			"account_id":                filter.AccountID,
			"region":                    filter.Region,
			"resource_type":             filter.ResourceType,
			"environment":               filter.Environment,
			"include_dns":               filter.IncludeDNS,
			"include_security_findings": filter.IncludeSecurityFindings,
		},
		"limit":     filter.Limit,
		"truncated": result.Truncated,
	}
	var nextArgs map[string]any
	hasMore := result.NextCursor != ""
	if hasMore {
		payload["next_cursor"] = result.NextCursor
		nextArgs = map[string]any{"cursor": result.NextCursor}
	}
	totalItems := querycontract.IntVal(result.Summary, "total_items")
	if slices.Contains(result.PartialReasons, "candidate_cap_reached") {
		pageMeta := pagination.CursorLowerBound(len(result.Items), filter.Limit, filter.HasCursor, hasMore, nextArgs, "").WithMinTotalCount(totalItems)
		pageMeta.TotalCountAccuracy = pagination.AccuracyLowerBound
		payload["pagination"] = pageMeta
	} else {
		payload["pagination"] = pagination.CursorExact(len(result.Items), filter.Limit, totalItems, filter.HasCursor, hasMore, nextArgs, "")
	}
	partialReasons := result.PartialReasons
	var omissions []querycontract.TruthOmission
	if filter.IncludeSecurityFindings {
		if secReason, omission := enrichPageWithSecurityFindings(ctx, h.Neo4j, result.Items, access); secReason != "" {
			partialReasons = append(partialReasons, secReason)
			if omission != nil {
				omissions = append(omissions, *omission)
			}
		}
	}
	var (
		live       k8squery.LiveSection
		liveReason string
		obs        obsassets.EnrichmentSection
		obsReason  string
		inc        incident.FleetEnrichmentSection
		incReason  string
		wg         sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		live, liveReason = liveKubernetesSection(ctx, span, h.LiveKubernetes, result.Repo.ID, access)
	}()
	go func() {
		defer wg.Done()
		obs, obsReason = observabilitySection(ctx, span, h.Logger, h.Observability, result.Repo.ID, access)
	}()
	go func() {
		defer wg.Done()
		inc, incReason = incidentsSection(ctx, span, h.Logger, h.IncidentFleet, result.Repo.ID, access)
	}()
	wg.Wait()
	payload["live_kubernetes"] = live.Map()
	if liveReason != "" {
		partialReasons = append(partialReasons, liveReason)
	}
	payload["observability"] = obs.Map()
	if obsReason != "" {
		partialReasons = append(partialReasons, obsReason)
	}
	payload["incidents"] = inc.Map()
	if incReason != "" {
		partialReasons = append(partialReasons, incReason)
	}
	if len(partialReasons) > 0 {
		payload["partial_reasons"] = partialReasons
	}
	return payload, omissions
}
