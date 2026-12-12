// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/environment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	route             = "/api/v0/repositories/{repo_id}/working-context"
	maxFilterLength   = 128
	budgetFailMessage = "repository working context exceeded its byte budget"
)

// errBudgetExceeded reports a response that could not be trimmed under
// MaxResponseBytes. fitBudget makes it unreachable for bounded strings; the
// handler still checks rather than write an over-budget body.
var errBudgetExceeded = errors.New("working context response exceeded byte budget")

// Handler serves GET /api/v0/repositories/{repo_id}/working-context.
type Handler struct {
	Neo4j   querycontract.GraphQuery
	Content querycontract.ContentStore
	Profile querycontract.QueryProfile
	Logger  *slog.Logger
}

// Mount registers GET /api/v0/repositories/{repo_id}/working-context on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/repositories/{repo_id}/working-context", h.GetRepositoryWorkingContext)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

// GetRepositoryWorkingContext answers one repository's bounded working
// context: its GitOps, platform, CI/CD, and package/Terraform relationships,
// environments, reverse-dependent count, and risk tier, always under
// MaxResponseBytes.
func (h *Handler) GetRepositoryWorkingContext(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(tracing.HandlerTracer(), r, telemetry.SpanQueryRepositoryWorkingContext, route, Capability)
	defer span.End()
	finishErr := func(outcome string) {
		recordQueryDuration(r.Context(), start, outcome)
		recordQueryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if !querycontract.RequireContextOverview(w, r, h.profile(), "repository working context requires authoritative graph truth") {
		finishErr("unsupported_capability")
		return
	}
	repoSelector := querycontract.PathParam(r, "repo_id")
	if repoSelector == "" {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, "repo_id is required")
		return
	}
	envFilter := strings.TrimSpace(querycontract.QueryParam(r, "environment"))
	if len(envFilter) > maxFilterLength {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("environment must be at most %d characters", maxFilterLength))
		return
	}
	envFilter = environment.Canonical(envFilter)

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
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, h.Neo4j, h.Content, repoSelector, access, Capability)
	if !ok {
		finishErr("not_found")
		return
	}

	repoRow, err := h.Neo4j.RunSingle(r.Context(), RepoLookupCypher, map[string]any{"repo_id": repoID})
	if err != nil {
		h.writeGraphFailure(w, r, span, err, finishErr)
		return
	}
	if repoRow == nil {
		finishErr("not_found")
		querycontract.WriteError(w, http.StatusNotFound, "repository not found")
		return
	}
	facts, err := loadGraphFacts(r.Context(), h.Neo4j, repoID, access)
	if err != nil {
		h.writeGraphFailure(w, r, span, err, finishErr)
		return
	}

	resp := assemble(repoRow, repoID, facts, envFilter)
	truth := querycontract.BuildTruthEnvelope(h.profile(), Capability, querycontract.TruthBasisAuthoritativeGraph, "bounded repository working context from live graph relationships")
	size, err := fitBudget(&resp, truth)
	if err == nil && size >= MaxResponseBytes {
		err = errBudgetExceeded
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, budgetFailMessage)
		finishErr("budget_exceeded")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, budgetFailMessage)
		return
	}

	span.SetAttributes(
		attribute.Bool("eshu.scoped", access.Scoped()),
		attribute.Int("eshu.response_bytes", size),
		attribute.Int("eshu.reverse_dependents", resp.ReverseDependentsCount),
		attribute.String("eshu.risk_tier", resp.RiskTier),
		attribute.Bool("eshu.relationship_scan_truncated", resp.Budget.RelationshipScanTruncated),
		attribute.Bool("eshu.byte_budget_trimmed", resp.Budget.ByteBudgetTrimmed),
	)
	if resp.Budget.RelationshipScanTruncated && h.Logger != nil {
		h.Logger.WarnContext(r.Context(), "repository working context relationship scan hit its limit",
			slog.Int("scan_limit", RelationshipScanLimit), slog.String("outcome", "scan_truncated"))
	}
	recordQueryDuration(r.Context(), start, "ok")
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func (h *Handler) writeGraphFailure(w http.ResponseWriter, r *http.Request, span trace.Span, err error, finishErr func(string)) {
	span.RecordError(err)
	span.SetStatus(codes.Error, "repository working context read failed")
	var readErr *ReadError
	if errors.As(err, &readErr) {
		span.SetAttributes(attribute.String("eshu.read_stage", string(readErr.Stage)))
	}
	if tracing.WriteGraphReadError(w, r, err, Capability) {
		finishErr("backend_unavailable")
		return
	}
	finishErr("query_error")
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "repository working context query failed")
}

// assemble builds the response from the graph facts, before string bounds and
// the byte budget are applied.
func assemble(repoRow map[string]any, repoID string, facts graphFacts, envFilter string) Response {
	rel := buildRelationshipSections(facts)
	envs, envCount := buildEnvironments(facts.environments, envFilter, facts.envTruncated)
	signals := RiskSignals{
		ReverseDependents: facts.reverseDependents,
		GitOpsTargets:     rel.gitOpsTargets,
		PlatformConsumers: len(facts.consumers),
		Environments:      envCount,
	}
	resp := Response{
		Repo: RepoIdentity{
			ID:        querycontract.FirstNonEmptyString(querycontract.StringVal(repoRow, "id"), repoID),
			Name:      querycontract.StringVal(repoRow, "name"),
			RepoSlug:  querycontract.StringVal(repoRow, "repo_slug"),
			RemoteURL: querycontract.StringVal(repoRow, "remote_url"),
		},
		Filters:                 Filters{Environment: envFilter},
		GitOpsControllers:       rel.gitOps,
		PlatformProviders:       buildPlatformSection(facts),
		CICDDependencies:        rel.ci,
		PackageAndTFDeps:        rel.pkg,
		OtherRelationshipsCount: rel.otherEdges,
		Environments:            envs,
		ReverseDependentsCount:  facts.reverseDependents,
		ReverseDependentsSample: reverseSample(facts.incoming),
		RiskTier:                riskTier(signals),
		RiskSignals:             signals,
		Budget: Budget{
			MaxBytes:                  MaxResponseBytes,
			RelationshipScanLimit:     RelationshipScanLimit,
			RelationshipScanTruncated: facts.scanTruncated,
		},
	}
	boundStrings(&resp)
	return resp
}
