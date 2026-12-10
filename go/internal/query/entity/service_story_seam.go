// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	deployedinfra "github.com/eshu-hq/eshu/go/internal/query/repository/deployed/infra"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	artifacts "github.com/eshu-hq/eshu/go/internal/query/repositoryartifacts"
	"github.com/eshu-hq/eshu/go/internal/query/service"
)

// BuildServiceStoryEnvelope builds the service-story dossier and its truth
// envelope without writing HTTP. It is the reusable seam behind getServiceStory:
// the HTTP handler maps the returned (data, truth, status, errEnv) onto the wire,
// and other in-process composers (the service intelligence report) reuse the same
// truth-preserving build. It returns a non-nil errEnv with the matching HTTP
// status on every failure path — capability gate, invalid argument, no repository
// access, ambiguous or not-found selector, and internal enrichment errors — so
// callers never re-implement service resolution.
//
// The access-scope filter and capability gate are enforced here, so any caller
// inherits the same scoped-token and profile semantics as the HTTP route.
func (h *Handler) BuildServiceStoryEnvelope(
	ctx context.Context,
	selector service.WorkloadSelector,
	operation string,
) (data map[string]any, truth *querycontract.TruthEnvelope, status int, errEnv *querycontract.ErrorEnvelope) {
	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.context_overview") {
		return nil, nil, http.StatusNotImplemented, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeUnsupportedCapability,
			Message:    "service story requires authoritative platform context truth",
			Capability: "platform_impact.context_overview",
			Profiles:   &querycontract.ErrorProfiles{Current: h.profile(), Required: querycontract.RequiredProfile("platform_impact.context_overview")},
		}
	}
	if selector.ServiceName == "" {
		return nil, nil, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeInvalidArgument,
			Message:    "service_name is required",
			Capability: "platform_impact.context_overview",
		}
	}
	if querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return nil, nil, http.StatusNotFound, serviceStoryNotFoundError()
	}

	workloadCtx, err := h.fetchServiceWorkloadContextWithSelector(ctx, ServiceWorkloadSelector(selector), operation)
	if err != nil {
		status, errEnv := serviceStoryResolutionError(ctx, err)
		return nil, nil, status, errEnv
	}
	if workloadCtx == nil {
		return nil, nil, http.StatusNotFound, serviceStoryNotFoundError()
	}

	if err := service.EnrichServiceQueryContextWithOptions(ctx, h.Neo4j, h.Content, workloadCtx, service.QueryEnrichmentOptions{
		IncludeRelatedModuleUsage: true,
		Logger:                    h.Logger,
		Instruments:               h.Instruments,
		Operation:                 operation,
		DownstreamReadLimit:       selector.DownstreamReadLimit,
	}); err != nil {
		if status, errEnv, ok := querycontract.GraphReadErrorEnvelope(err, "platform_impact.context_overview"); ok {
			return nil, nil, status, errEnv
		}
		if unavailableSentinel(ctx, err, querycontract.ErrContentSubstringIndexesNotReady) {
			return nil, nil, http.StatusServiceUnavailable, serviceStoryContentIndexesNotReadyError()
		}
		status, errEnv := tracing.ServerFailureEnvelope(ctx, err, serviceStoryEnrichmentFailedMessage, "platform_impact.context_overview")
		return nil, nil, status, errEnv
	}

	timer := service.StartServiceQueryStage(ctx, h.Logger, operation, safeStr(workloadCtx, "name"), safeStr(workloadCtx, "repo_id"), "ci_cd_evidence")
	ciCDEvidence, err := artifacts.LoadRepositoryScopedCICDEvidence(ctx, h.Content, h.CICDRunCorrelations, safeStr(workloadCtx, "repo_id"))
	timer.Done(ctx, slog.Bool("has_result", len(ciCDEvidence) > 0), slog.Bool("error", err != nil))
	if err != nil {
		if status, errEnv, ok := querycontract.GraphReadErrorEnvelope(err, "platform_impact.context_overview"); ok {
			return nil, nil, status, errEnv
		}
		status, errEnv := tracing.ServerFailureEnvelope(ctx, err, serviceStoryCICDEvidenceFailedMessage, "platform_impact.context_overview")
		return nil, nil, status, errEnv
	}
	if len(ciCDEvidence) > 0 {
		workloadCtx["ci_cd_evidence"] = ciCDEvidence
	}

	if h.ContainerImageIdentities != nil && h.SBOMAttachments != nil {
		timer := service.StartServiceQueryStage(ctx, h.Logger, operation, safeStr(workloadCtx, "name"), safeStr(workloadCtx, "repo_id"), "supply_chain_evidence")
		if err := h.enrichServiceStorySupplyChainEvidence(ctx, workloadCtx); err != nil {
			timer.Done(ctx, slog.Bool("error", true))
			if status, errEnv, ok := querycontract.GraphReadErrorEnvelope(err, "platform_impact.context_overview"); ok {
				return nil, nil, status, errEnv
			}
			status, errEnv := tracing.ServerFailureEnvelope(ctx, err, serviceStorySupplyChainFailedMessage, "platform_impact.context_overview")
			return nil, nil, status, errEnv
		}
		imagePackage := service.StorySupplyChainImagePackage(workloadCtx)
		timer.Done(
			ctx,
			slog.Int("image_ref_count", len(querycontract.StringSliceVal(imagePackage, "candidate_image_refs"))),
			slog.Int("evidence_count", len(querycontract.MapSliceValue(imagePackage, "evidence"))),
			slog.Int("missing_count", len(querycontract.StringSliceVal(imagePackage, "missing_evidence"))),
		)
	}

	if repoID := safeStr(workloadCtx, "repo_id"); repoID != "" && h.Neo4j != nil {
		deployedInfra, err := deployedinfra.BuildStorySummary(
			ctx,
			h.Neo4j,
			deployedinfra.RepoRef{ID: repoID, Name: safeStr(workloadCtx, "repo_name")},
			querycontract.RepositoryAccessFilterFromContext(ctx),
		)
		if err != nil {
			if status, errEnv, ok := querycontract.GraphReadErrorEnvelope(err, "platform_impact.context_overview"); ok {
				return nil, nil, status, errEnv
			}
			status, errEnv := tracing.ServerFailureEnvelope(ctx, err, serviceStoryDeployedInfraFailedMessage, "platform_impact.context_overview")
			return nil, nil, status, errEnv
		}
		if deployedinfra.HasSummaryItems(deployedInfra) {
			workloadCtx["deployed_infrastructure"] = deployedInfra
		}
	}

	workloadID := safeStr(workloadCtx, "id")
	repoID := safeStr(workloadCtx, "repo_id")
	if repoID != "" {
		h.attachServiceStoryLiveKubernetes(ctx, workloadCtx, operation, repoID)
	}
	if workloadID != "" || repoID != "" {
		h.attachServiceStoryObservability(ctx, workloadCtx, operation, workloadID, repoID)
		h.attachServiceStoryIncidents(ctx, workloadCtx, operation, workloadID, repoID)
	}

	data = service.BuildServiceStoryResponse(selector.ServiceName, workloadCtx)
	truth = querycontract.BuildTruthEnvelope(
		h.profile(),
		"platform_impact.context_overview",
		querycontract.TruthBasisHybrid,
		"resolved from service dossier and platform evidence",
	)
	return data, truth, http.StatusOK, nil
}

// serviceStoryResolutionError maps a workload-resolution error to a status and
// error envelope, preserving the ambiguity candidate details and not-found
// classification the HTTP handler returns.
//
// A failure that is not a fence or graph verdict answers 500 with a fixed
// message, never the error text, which carries the backend error (#7626): a
// repo-selector lookup failure answers selector.LookupFailureMessage and any
// other failure serviceStoryQueryFailedMessage. A client cancel answers 499
// instead. This seam returns an envelope rather than writing a response, so
// tracing.ServerFailureEnvelope marks ctx's span itself; every caller, HTTP or
// in-process, gets the same signal.
func serviceStoryResolutionError(ctx context.Context, err error) (int, *querycontract.ErrorEnvelope) {
	var ambiguous serviceWorkloadAmbiguousError
	if errors.As(err, &ambiguous) {
		return http.StatusConflict, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeAmbiguous,
			Message:    ambiguous.Error(),
			Capability: "platform_impact.context_overview",
			Details: map[string]any{
				"status":     "ambiguous",
				"selector":   ambiguous.Selector,
				"candidates": serviceWorkloadCandidateMaps(ambiguous.Candidates),
				"truncated":  ambiguous.Truncated,
			},
		}
	}
	var repoAmbiguous selector.AmbiguousError
	if errors.As(err, &repoAmbiguous) {
		return http.StatusConflict, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeAmbiguous,
			Message:    repoAmbiguous.Error(),
			Capability: "platform_impact.context_overview",
			Details:    selector.AmbiguousDetails(repoAmbiguous),
		}
	}
	var notFound selector.NotFoundError
	if errors.As(err, &notFound) {
		return http.StatusNotFound, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeScopeNotFound,
			Message:    notFound.Error(),
			Capability: "platform_impact.context_overview",
		}
	}
	if status, errEnv, ok := querycontract.GraphReadErrorEnvelope(err, "platform_impact.context_overview"); ok {
		return status, errEnv
	}
	if selector.IsLookupFailure(err) {
		return tracing.ServerFailureEnvelope(ctx, err, selector.LookupFailureMessage, "platform_impact.context_overview")
	}
	return tracing.ServerFailureEnvelope(ctx, err, serviceStoryQueryFailedMessage, "platform_impact.context_overview")
}

func serviceStoryNotFoundError() *querycontract.ErrorEnvelope {
	return &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeNotFound,
		Message:    "service not found",
		Capability: "platform_impact.context_overview",
	}
}

// serviceStoryContentIndexesNotReadyError is the 503 envelope for enrichment
// that needs content substring indexes the store has not built yet. Its
// message is the sentinel's own text, never the wrapped error's (#7674).
func serviceStoryContentIndexesNotReadyError() *querycontract.ErrorEnvelope {
	return &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeBackendUnavailable,
		Message:    querycontract.ErrContentSubstringIndexesNotReady.Error(),
		Capability: "platform_impact.context_overview",
	}
}

// attachServiceStoryLiveKubernetes adds the live Kubernetes objects the
// service's repository deploys. The section is attached when objects are bound
// or the live read failed; a failure is logged and recorded on the request span
// and never fails the story.
func (h *Handler) attachServiceStoryLiveKubernetes(ctx context.Context, workloadCtx map[string]any, operation, repoID string) {
	timer := service.StartServiceQueryStage(ctx, h.Logger, operation, safeStr(workloadCtx, "name"), repoID, "live_kubernetes")
	section, err := h.LiveKubernetes.ForRepository(ctx, repoID, kubernetes.GrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx)))
	timer.Done(ctx, slog.String("live_status", string(section.Status)), slog.Int("live_objects", section.Count), slog.Bool("error", err != nil))
	if err != nil {
		trace.SpanFromContext(ctx).RecordError(err)
	}
	if section.Count > 0 || section.Status == kubernetes.LiveSectionReadFailed {
		workloadCtx["live_kubernetes"] = section.Map()
	}
}

// attachServiceStoryObservability adds bounded dashboards, alert rules, firing
// alert counts, and OBSERVED_CALLS for the service's workload (or repository
// fallback when no workload ID is present). A failure is recorded on the span,
// logged as a structured warning, and never fails the story.
func (h *Handler) attachServiceStoryObservability(ctx context.Context, workloadCtx map[string]any, operation, workloadID, repoID string) {
	timer := service.StartServiceQueryStage(ctx, h.Logger, operation, safeStr(workloadCtx, "name"), repoID, "observability")
	grant := obsassets.GrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx))
	var (
		section obsassets.EnrichmentSection
		err     error
	)
	if workloadID != "" {
		section, err = h.Observability.ForWorkload(ctx, workloadID, grant)
	} else {
		section, err = h.Observability.ForRepository(ctx, repoID, grant)
	}
	timer.Done(ctx, slog.String("observability_status", string(section.Status)), slog.Int("observability_count", section.Count), slog.Bool("error", err != nil))
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.observability.status", string(section.Status)),
		attribute.Int("eshu.observability.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "service story observability enrichment failed",
				telemetry.FailureClassAttr("observability_enrichment_read_failed"),
				"workload_id", workloadID,
				"repo_id", repoID,
				"error", err.Error(),
			)
		}
	}
	if section.Count > 0 || section.Status == obsassets.EnrichmentStatusReadFailed {
		workloadCtx["observability"] = section.Map()
	}
}

// attachServiceStoryIncidents adds bounded PagerDuty services, escalation
// policies, redacted on-call schedules, and recent incidents for the service's
// workload (or repository fallback when no workload ID is present). A failure
// is recorded on the span, logged as a structured warning, and never fails the
// story.
func (h *Handler) attachServiceStoryIncidents(ctx context.Context, workloadCtx map[string]any, operation, workloadID, repoID string) {
	timer := service.StartServiceQueryStage(ctx, h.Logger, operation, safeStr(workloadCtx, "name"), repoID, "incidents")
	grant := incident.FleetGrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx))
	var (
		section incident.FleetEnrichmentSection
		err     error
	)
	if workloadID != "" {
		section, err = h.IncidentFleet.ForWorkload(ctx, workloadID, grant)
	} else {
		section, err = h.IncidentFleet.ForRepository(ctx, repoID, grant)
	}
	timer.Done(ctx, slog.String("incidents_status", string(section.Status)), slog.Int("incidents_count", section.Count), slog.Bool("error", err != nil))
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.incidents.status", string(section.Status)),
		attribute.Int("eshu.incidents.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "service story incidents enrichment failed",
				telemetry.FailureClassAttr("incident_fleet_read_failed"),
				"workload_id", workloadID,
				"repo_id", repoID,
				"error", err.Error(),
			)
		}
	}
	if section.Count > 0 || section.Status == incident.FleetSectionReadFailed {
		workloadCtx["incidents"] = section.Map()
	}
}
