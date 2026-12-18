// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"fmt"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Standalone route constants so scripts/verify-openapi.sh resolves every
// HandleFunc registration cleanly.
const runsRoute = "GET /api/v0/ci-cd/runs"

const deploymentsRoute = "GET /api/v0/ci-cd/deployments"

const (
	runsListFailedMessage        = "CI/CD runs read failed"
	deploymentsListFailedMessage = "CI/CD deployments read failed"
	readModelUnavailableMessage  = "CI/CD runs and deployments require the Postgres read-model store"
)

func (h *Handler) mountReadModelRoutes(mux *http.ServeMux) {
	mux.HandleFunc(runsRoute, h.listRuns)
	mux.HandleFunc(deploymentsRoute, h.listDeployments)
}

func (h *Handler) gateReadModel(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, readModelUnavailableMessage,
			querycontract.ErrorCodeUnsupportedCapability, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	if h.ReadModel == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable, readModelUnavailableMessage,
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	return true
}

func parseReadModelLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return readModelDefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > readModelMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", readModelMaxLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryCICDRunsList, runsRoute, CapabilityRuns)
	defer span.End()

	if !h.gateReadModel(w, r, CapabilityRuns) {
		return
	}
	limit, ok := parseReadModelLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		hasCursor := querycontract.QueryParam(r, "cursor") != ""
		body := map[string]any{
			"runs": []RunRow{}, "count": 0, "limit": limit, "truncated": false,
			"pagination": pagination.CursorExact(0, limit, 0, hasCursor, false, nil, ""),
		}
		attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, 0, false)
		querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(h.profile(), CapabilityRuns, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead))
		return
	}
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, nil, h.Content, querycontract.QueryParam(r, "repository_id"), access, CapabilityRuns)
	if !ok {
		return
	}
	match := RunMatch{
		RepositoryID: repoID,
		WorkflowName: querycontract.QueryParam(r, "workflow_name"),
		CommitSHA:    querycontract.QueryParam(r, "commit_sha"),
		Branch:       querycontract.QueryParam(r, "branch"),
		Environment:  querycontract.QueryParam(r, "environment"),
		Status:       querycontract.QueryParam(r, "status"),
		Provider:     querycontract.QueryParam(r, "provider"),
		ScopeID:      querycontract.QueryParam(r, "scope_id"),
	}
	var after *RunKeyset
	if rawCursor := querycontract.QueryParam(r, "cursor"); rawCursor != "" {
		decoded, err := decodeRunCursor(rawCursor, match)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}

	rows, err := h.ReadModel.ListRuns(r.Context(), RunsFilter{
		Match: match,
		Grant: ReadModelGrantFromAccess(access),
		After: after,
		Limit: limit + 1,
	})
	if err != nil {
		writeCICDReadFailure(w, r, err, CapabilityRuns, runsListFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	var nextArgs map[string]any
	body := map[string]any{
		"runs":      rows,
		"count":     len(rows),
		"limit":     limit,
		"truncated": truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeRunCursor(match, RunKeyset{
			StartedAt:  last.StartedAt,
			ScopeID:    last.ScopeID,
			Provider:   last.Provider,
			RunID:      last.RunID,
			RunAttempt: last.RunAttempt,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, len(rows), truncated)
	span.SetAttributes(attribute.Int("eshu.cicd_runs.count", len(rows)), attribute.Bool("eshu.cicd_runs.truncated", truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(), CapabilityRuns, querycontract.TruthBasisSemanticFacts,
		"resolved from the indexed cicd_runs_current current-state read model",
	))
}

func (h *Handler) listDeployments(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryCICDDeploymentsList, deploymentsRoute, CapabilityDeployments)
	defer span.End()

	if !h.gateReadModel(w, r, CapabilityDeployments) {
		return
	}
	limit, ok := parseReadModelLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		hasCursor := querycontract.QueryParam(r, "cursor") != ""
		body := map[string]any{
			"deployments": []DeploymentRow{}, "count": 0, "limit": limit, "truncated": false,
			"pagination": pagination.CursorExact(0, limit, 0, hasCursor, false, nil, ""),
		}
		attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, 0, false)
		querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(h.profile(), CapabilityDeployments, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead))
		return
	}
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, nil, h.Content, querycontract.QueryParam(r, "repository_id"), access, CapabilityDeployments)
	if !ok {
		return
	}
	match := DeploymentMatch{
		RepositoryID: repoID,
		Environment:  querycontract.QueryParam(r, "environment"),
		CommitSHA:    querycontract.QueryParam(r, "commit_sha"),
		Branch:       querycontract.QueryParam(r, "branch"),
		Status:       querycontract.QueryParam(r, "status"),
		Provider:     querycontract.QueryParam(r, "provider"),
		ScopeID:      querycontract.QueryParam(r, "scope_id"),
	}
	var after *DeploymentKeyset
	if rawCursor := querycontract.QueryParam(r, "cursor"); rawCursor != "" {
		decoded, err := decodeDeploymentCursor(rawCursor, match)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}

	rows, err := h.ReadModel.ListDeployments(r.Context(), DeploymentsFilter{
		Match: match,
		Grant: ReadModelGrantFromAccess(access),
		After: after,
		Limit: limit + 1,
	})
	if err != nil {
		writeCICDReadFailure(w, r, err, CapabilityDeployments, deploymentsListFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	var nextArgs map[string]any
	body := map[string]any{
		"deployments": rows,
		"count":       len(rows),
		"limit":       limit,
		"truncated":   truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeDeploymentCursor(match, DeploymentKeyset{
			ProviderCreatedAt: last.ProviderCreatedAt,
			ScopeID:           last.ScopeID,
			Provider:          last.Provider,
			DeploymentID:      last.DeploymentID,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	if len(rows) == 0 && after == nil && (repoID != "" || match.ScopeID != "") {
		h.attachDeploymentCoverage(r.Context(), body, DeploymentCoverageFilter{
			RepositoryID: repoID,
			ScopeID:      match.ScopeID,
			Grant:        ReadModelGrantFromAccess(access),
		})
	}
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorCICDRun, len(rows), truncated)
	span.SetAttributes(attribute.Int("eshu.cicd_deployments.count", len(rows)), attribute.Bool("eshu.cicd_deployments.truncated", truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(), CapabilityDeployments, querycontract.TruthBasisSemanticFacts, deploymentsTruthReason,
	))
}
