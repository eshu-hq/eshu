// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// Standalone route constants so scripts/verify-openapi.sh resolves every
// HandleFunc registration cleanly.
const dashboardsRoute = "GET /api/v0/observability/dashboards"

const rulesRoute = "GET /api/v0/observability/rules"

const signalsRoute = "GET /api/v0/observability/signals"

const (
	assetsUnavailableMessage      = "observability assets require the observability_assets_current read model"
	graphBinderUnavailableMessage = "workload_id, repo_id, and pagerduty_service_id filters require the observability graph binding reader"
	listDashboardsFailedMessage   = "list observability dashboards failed"
	listRulesFailedMessage        = "list observability rules failed"
	listSignalsFailedMessage      = "list observability signals failed"
)

// Graph binding omission sections.
const (
	omissionWorkloadBinding            = "workload_binding"
	omissionWorkloadBindingNotGranted  = "workload_binding.not_granted"
	omissionRepoBinding                = "repo_binding"
	omissionRepoBindingNotGranted      = "repo_binding.not_granted"
	omissionPagerDutyBinding           = "pagerduty_service_binding"
	omissionPagerDutyBindingNotGranted = "pagerduty_service_binding.not_granted"
)

// Handler serves the bounded fleet observability read endpoints:
//   - GET /api/v0/observability/dashboards
//   - GET /api/v0/observability/rules
//   - GET /api/v0/observability/signals
type Handler struct {
	Assets  ObservabilityAssetStore
	Binder  AssetBinder
	Profile querycontract.QueryProfile
}

// Mount registers the three fleet observability asset query routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc(dashboardsRoute, h.listDashboards)
	mux.HandleFunc(rulesRoute, h.listRules)
	mux.HandleFunc(signalsRoute, h.listSignals)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

type endpointSpec struct {
	route         string
	spanName      string
	capability    string
	responseKey   string
	allowedKinds  []string
	failedMessage string
}

var (
	dashboardsEndpoint = endpointSpec{
		route:         dashboardsRoute,
		spanName:      SpanQueryObservabilityDashboardsList,
		capability:    CapabilityDashboards,
		responseKey:   "dashboards",
		allowedKinds:  DashboardAssetKinds,
		failedMessage: listDashboardsFailedMessage,
	}
	rulesEndpoint = endpointSpec{
		route:         rulesRoute,
		spanName:      SpanQueryObservabilityRulesList,
		capability:    CapabilityRules,
		responseKey:   "rules",
		allowedKinds:  RuleAssetKinds,
		failedMessage: listRulesFailedMessage,
	}
	signalsEndpoint = endpointSpec{
		route:         signalsRoute,
		spanName:      SpanQueryObservabilitySignalsList,
		capability:    CapabilitySignals,
		responseKey:   "signals",
		allowedKinds:  SignalAssetKinds,
		failedMessage: listSignalsFailedMessage,
	}
)

func (h *Handler) listDashboards(w http.ResponseWriter, r *http.Request) {
	h.listAssets(w, r, dashboardsEndpoint, CapabilityDashboards)
}

func (h *Handler) listRules(w http.ResponseWriter, r *http.Request) {
	h.listAssets(w, r, rulesEndpoint, CapabilityRules)
}

func (h *Handler) listSignals(w http.ResponseWriter, r *http.Request) {
	h.listAssets(w, r, signalsEndpoint, CapabilitySignals)
}

func (h *Handler) gateAssets(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, assetsUnavailableMessage,
			querycontract.ErrorCodeUnsupportedCapability, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	if h.Assets == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable, assetsUnavailableMessage,
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	return true
}

func parseLimit(r *http.Request) (int, error) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return DefaultLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > MaxLimit {
		return 0, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidAssetFilter, MaxLimit)
	}
	return limit, nil
}

func parseAssetMatch(r *http.Request, allowedKinds []string) (AssetMatch, error) {
	m := AssetMatch{
		Query:              querycontract.QueryParam(r, "q"),
		Provider:           querycontract.QueryParam(r, "provider"),
		State:              querycontract.QueryParam(r, "state"),
		Severity:           querycontract.QueryParam(r, "severity"),
		Namespace:          querycontract.QueryParam(r, "namespace"),
		ServiceName:        querycontract.QueryParam(r, "service_name"),
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
		AssetKind:          querycontract.QueryParam(r, "asset_kind"),
		WorkloadID:         querycontract.QueryParam(r, "workload_id"),
		RepoID:             querycontract.QueryParam(r, "repo_id"),
		PagerDutyServiceID: querycontract.QueryParam(r, "pagerduty_service_id"),
	}
	if err := m.validate(allowedKinds); err != nil {
		return AssetMatch{}, err
	}
	return m, nil
}

func (h *Handler) resolveGraphBindings(
	w http.ResponseWriter,
	r *http.Request,
	m *AssetMatch,
	grant AssetGrant,
	spec endpointSpec,
	capability string,
) ([]querycontract.TruthOmission, bool) {
	if !m.hasGraphFilter() {
		return nil, true
	}
	if h.Binder == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable, graphBinderUnavailableMessage,
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(), querycontract.RequiredProfile(capability))
		return nil, false
	}

	var (
		omissions []querycontract.TruthOmission
		keys      []AssetKey
		haveKeys  bool
	)

	applyBinding := func(name, section, notGrantedSection string, binding AssetBinding) {
		status := "bound"
		switch {
		case binding.NotGranted:
			status = "not_granted"
			omissions = append(omissions, querycontract.TruthOmission{Section: notGrantedSection, Detail: "omitted"})
		case binding.Truncated:
			status = "truncated"
			omissions = append(omissions, querycontract.TruthOmission{Section: section, Detail: "omitted", Total: GraphBindingMaxAssets})
		}
		trace.SpanFromContext(r.Context()).SetAttributes(
			attribute.String("eshu.observability."+name+"_binding.status", status),
			attribute.Int("eshu.observability."+name+"_binding.keys", len(binding.Keys)),
		)
		if !haveKeys {
			keys = binding.Keys
			haveKeys = true
			return
		}
		keys = intersectAssetKeys(keys, binding.Keys)
	}

	if m.WorkloadID != "" {
		binding, err := h.Binder.BindWorkloadAssets(r.Context(), m.WorkloadID, grant, m.AssetKinds, GraphBindingMaxAssets)
		if err != nil {
			writeAssetReadFailure(w, r, err, capability, spec.failedMessage)
			return nil, false
		}
		applyBinding("workload", omissionWorkloadBinding, omissionWorkloadBindingNotGranted, binding)
	}
	if m.RepoID != "" {
		binding, err := h.Binder.BindRepoAssets(r.Context(), m.RepoID, grant, m.AssetKinds, GraphBindingMaxAssets)
		if err != nil {
			writeAssetReadFailure(w, r, err, capability, spec.failedMessage)
			return nil, false
		}
		applyBinding("repo", omissionRepoBinding, omissionRepoBindingNotGranted, binding)
	}
	if m.PagerDutyServiceID != "" {
		binding, err := h.Binder.BindPagerDutyServiceAssets(r.Context(), m.PagerDutyServiceID, grant, m.AssetKinds, GraphBindingMaxAssets)
		if err != nil {
			writeAssetReadFailure(w, r, err, capability, spec.failedMessage)
			return nil, false
		}
		applyBinding("pagerduty_service", omissionPagerDutyBinding, omissionPagerDutyBindingNotGranted, binding)
	}

	m.HasBoundKeys = true
	if keys == nil {
		keys = []AssetKey{}
	}
	m.BoundKeys = keys
	return omissions, true
}

func (h *Handler) listAssets(w http.ResponseWriter, r *http.Request, spec endpointSpec, capability string) {
	r, span := startQueryHandlerSpan(r, spec.spanName, spec.route, capability)
	defer span.End()

	if !h.gateAssets(w, r, capability) {
		return
	}
	limit, err := parseLimit(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	match, err := parseAssetMatch(r, spec.allowedKinds)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var after *AssetKeyset
	if token := querycontract.QueryParam(r, "cursor"); token != "" {
		if after, err = decodeAssetCursor(token, match); err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	grant := GrantFromAccess(querycontract.RepositoryAccessFilterFromContext(r.Context()))
	envelope := querycontract.BuildTruthEnvelope(h.profile(), capability, querycontract.TruthBasisRuntimeState,
		"resolved from the observability_assets_current read model in fleet browse keyset order")
	rows := []AssetRow{}

	switch {
	case grant.Empty():
		envelope = querycontract.BuildTruthEnvelope(h.profile(), capability, querycontract.TruthBasisNoBackendRead,
			"scoped token grants authorize no scopes; observability assets are empty")
	default:
		omissions, ok := h.resolveGraphBindings(w, r, &match, grant, spec, capability)
		if !ok {
			return
		}
		envelope.Omissions = append(envelope.Omissions, omissions...)
		if !match.HasBoundKeys || len(match.BoundKeys) > 0 {
			rows, err = h.Assets.ListAssets(r.Context(), AssetFilter{
				Match: match,
				Grant: grant,
				After: after,
				Limit: limit + 1,
			})
			if err != nil {
				writeAssetReadFailure(w, r, err, capability, spec.failedMessage)
				return
			}
		}
	}

	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []AssetRow{}
	}
	for i := range rows {
		rows[i].MetadataSummary = SanitizeMetadataSummary(rows[i].MetadataSummary)
	}
	body := map[string]any{
		spec.responseKey: rows,
		"count":          len(rows),
		"limit":          limit,
		"truncated":      truncated,
	}
	var nextArgs map[string]any
	if truncated && len(rows) > 0 {
		token, err := encodeAssetCursor(match, rows[len(rows)-1].keyset())
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, spec.failedMessage)
			return
		}
		body["next_cursor"] = token
		nextArgs = map[string]any{"cursor": token}
	}
	if grant.Empty() || (match.HasBoundKeys && len(match.BoundKeys) == 0) {
		body["pagination"] = pagination.CursorExact(0, limit, 0, after != nil, false, nil, "")
	} else {
		body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, envelope)
}

func writeAssetReadFailure(w http.ResponseWriter, r *http.Request, err error, capability, message string) {
	if errors.Is(err, errInvalidAssetFilter) {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Literal capability constants are required at each WriteGraphReadError callsite
	// so the static capability-matrix AST audit can verify every capability name.
	switch capability {
	case CapabilityDashboards:
		if tracing.WriteGraphReadError(w, r, err, CapabilityDashboards) {
			return
		}
	case CapabilityRules:
		if tracing.WriteGraphReadError(w, r, err, CapabilityRules) {
			return
		}
	case CapabilitySignals:
		if tracing.WriteGraphReadError(w, r, err, CapabilitySignals) {
			return
		}
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, message)
}
