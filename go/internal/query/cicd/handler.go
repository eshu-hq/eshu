// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"unicode/utf8"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	cicdRunCorrelationMaxLimit    = 200
	cicdRunCorrelationOperation   = "cicd_run_correlation_read"
	cicdRunCorrelationErrMaxBytes = 256
)

// Handler exposes reducer-owned CI/CD run correlation reads.
type Handler struct {
	Content      querycontract.ContentStore
	Correlations querycontract.CICDRunCorrelationStore
	Aggregates   RunCorrelationAggregateStore
	// ReadModel serves GET /api/v0/ci-cd/runs and GET /api/v0/ci-cd/deployments
	// over the migration 497 current-state tables. Nil fails closed with 503.
	ReadModel ReadModelStore
	// CollectorReadiness answers the configured-collector probe for the gated
	// CI/CD run-correlation list tool so an empty page reports not_configured
	// when the ci_cd_run collector is disabled. It is optional: a nil store
	// leaves the collector_readiness envelope off the response.
	CollectorReadiness querycontract.CollectorListReadinessStore
	Profile            querycontract.QueryProfile
	Logger             *slog.Logger
}

// Mount registers CI/CD query routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/ci-cd/run-correlations", h.listRunCorrelations)
	h.cicdRunCorrelationAggregateRoutes(mux)
	h.mountReadModelRoutes(mux)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) listRunCorrelations(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCICDRunCorrelations,
		"GET /api/v0/ci-cd/run-correlations",
		Capability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), Capability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"CI/CD run correlations require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}
	limit, ok := requiredRunCorrelationLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	repositorySelector := querycontract.QueryParam(r, "repository_id")
	filter := querycontract.CICDRunCorrelationFilter{
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
		RepositoryID:       repositorySelector,
		CommitSHA:          querycontract.QueryParam(r, "commit_sha"),
		Provider:           querycontract.QueryParam(r, "provider"),
		ProviderRunID:      querycontract.FirstNonEmpty(querycontract.QueryParam(r, "provider_run_id"), querycontract.QueryParam(r, "run_id")),
		ArtifactDigest:     querycontract.QueryParam(r, "artifact_digest"),
		ImageRef:           querycontract.QueryParam(r, "image_ref"),
		Environment:        querycontract.QueryParam(r, "environment"),
		Outcome:            querycontract.QueryParam(r, "outcome"),
		AfterCorrelationID: querycontract.QueryParam(r, "after_correlation_id"),
		Limit:              limit + 1,
	}
	if !filter.HasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "scope_id, repository_id, commit_sha, provider_run_id, artifact_digest, image_ref, or environment is required")
		return
	}
	if filter.ProviderRunID != "" && filter.Provider == "" && !filter.HasProviderRunDisambiguator() {
		querycontract.WriteError(w, http.StatusBadRequest, "provider is required when provider_run_id is the only anchor")
		return
	}
	if access.Empty() {
		h.writeEmptyRunCorrelationPage(w, r, limit)
		return
	}
	// A nil graph is deliberate: the read model needs no graph traversal, so
	// selector resolution must not issue a live graph read on this route.
	repositoryID, ok := selector.ResolveForRequestWithAccess(
		w,
		r,
		nil,
		h.Content,
		repositorySelector,
		access,
		Capability,
	)
	if !ok {
		return
	}
	filter.RepositoryID = repositoryID
	if h.Correlations == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"CI/CD run correlations require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	filter = runCorrelationFilterWithRepositoryAccess(filter, access)
	rows, err := h.Correlations.ListCICDRunCorrelations(r.Context(), filter)
	if err != nil {
		writeCICDReadFailure(w, r, err, Capability, runCorrelationsListFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]querycontract.CICDRunCorrelationResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, querycontract.CICDRunCorrelationResult(row))
	}
	const suggestedRollupTool = "count_ci_cd_run_correlations"
	hasCursor := filter.AfterCorrelationID != ""
	var nextArgs map[string]any
	body := map[string]any{
		"correlations":     results,
		"count":            len(results),
		"limit":            limit,
		"truncated":        truncated,
		"evidence_summary": h.runCorrelationEvidenceSummary(r.Context(), repositoryID, results, truncated),
	}
	if truncated && len(results) > 0 {
		lastID := results[len(results)-1].CorrelationID
		body["next_cursor"] = map[string]string{
			"after_correlation_id": lastID,
		}
		nextArgs = map[string]any{
			"after_correlation_id": lastID,
		}
	}
	body["pagination"] = h.buildRunCorrelationPagination(r.Context(), filter, len(results), limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, len(results), truncated)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned CI/CD run correlation facts; deployment promotion stays absent unless artifact identity evidence is exact",
	))
}

func (h *Handler) writeEmptyRunCorrelationPage(
	w http.ResponseWriter,
	r *http.Request,
	limit int,
) {
	hasCursor := querycontract.QueryParam(r, "after_correlation_id") != ""
	body := map[string]any{
		"correlations":     []querycontract.CICDRunCorrelationResult{},
		"count":            0,
		"limit":            limit,
		"truncated":        false,
		"pagination":       pagination.CursorExact(0, limit, 0, hasCursor, false, nil, "count_ci_cd_run_correlations"),
		"evidence_summary": h.runCorrelationEvidenceSummary(r.Context(), "", nil, false),
	}
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, 0, false)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned CI/CD run correlation facts; deployment promotion stays absent unless artifact identity evidence is exact",
	))
}

func runCorrelationFilterWithRepositoryAccess(
	filter querycontract.CICDRunCorrelationFilter,
	access querycontract.RepositoryAccessFilter,
) querycontract.CICDRunCorrelationFilter {
	if !access.Scoped() {
		return filter
	}
	filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
	filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
	return filter
}

func (h *Handler) buildRunCorrelationPagination(
	ctx context.Context,
	filter querycontract.CICDRunCorrelationFilter,
	returned int,
	limit int,
	hasCursor bool,
	truncated bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) pagination.Metadata {
	if !truncated && !hasCursor {
		return pagination.CursorExact(returned, limit, returned, false, false, nil, suggestedRollupTool)
	}
	if h != nil && h.Aggregates != nil && filter.ProviderRunID == "" &&
		(filter.Outcome == "" || isSupportedRunCorrelationOutcome(filter.Outcome)) {
		aggFilter := RunCorrelationAggregateFilter{
			ScopeID:              filter.ScopeID,
			RepositoryID:         filter.RepositoryID,
			CommitSHA:            filter.CommitSHA,
			Provider:             filter.Provider,
			ArtifactDigest:       filter.ArtifactDigest,
			ImageRef:             filter.ImageRef,
			Environment:          filter.Environment,
			Outcome:              filter.Outcome,
			AllowedRepositoryIDs: filter.AllowedRepositoryIDs,
			AllowedScopeIDs:      filter.AllowedScopeIDs,
		}
		count, err := h.Aggregates.CountRunCorrelations(ctx, aggFilter)
		if err == nil {
			return pagination.CursorExact(returned, limit, count.TotalCorrelations, hasCursor, truncated, nextArgs, suggestedRollupTool)
		}
		h.warnRunCorrelationCountFallback(ctx, filter.RepositoryID, err)
	}
	return pagination.CursorLowerBound(returned, limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
}

func (h *Handler) warnRunCorrelationCountFallback(ctx context.Context, repoID string, err error) {
	if err == nil {
		return
	}
	trace.SpanFromContext(ctx).RecordError(err)
	logger := slog.Default()
	if h != nil && h.Logger != nil {
		logger = h.Logger
	}
	errText := err.Error()
	if len(errText) > cicdRunCorrelationErrMaxBytes {
		cut := cicdRunCorrelationErrMaxBytes
		for cut > 0 && !utf8.RuneStart(errText[cut]) {
			cut--
		}
		errText = errText[:cut]
	}
	logger.WarnContext(ctx, "CI/CD run correlation count failed; degrading pagination to lower_bound",
		telemetry.EventAttr("cicd_query.stage_completed"),
		log.Operation(cicdRunCorrelationOperation),
		slog.String("stage", "cicd_run_correlation_count"),
		slog.String("repo_id", repoID),
		slog.Bool("error", true),
		slog.String("count_error", errText),
		slog.String("pagination_fallback", string(pagination.AccuracyLowerBound)),
	)
}

func requiredRunCorrelationLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > cicdRunCorrelationMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", cicdRunCorrelationMaxLimit))
		return 0, false
	}
	return limit, true
}
