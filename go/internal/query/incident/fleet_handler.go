// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Standalone route constants so scripts/verify-openapi.sh can resolve the
// HandleFunc registrations directly.
const fleetIncidentsRoute = "GET /api/v0/incidents"

const fleetPagerDutyServicesRoute = "GET /api/v0/incidents/services"

const fleetEscalationPoliciesRoute = "GET /api/v0/incidents/escalation-policies"

const fleetOnCallScheduleRoute = "GET /api/v0/incidents/oncall"

const (
	fleetIncidentsUnavailableMessage = "fleet incident listing requires the incidents_current read model"
	fleetPagerDutyUnavailableMessage = "PagerDuty entity queries require the pagerduty_entities_current read model"
	listIncidentsFailedMessage       = "list incidents failed"
	listPagerDutyServicesFailedMsg   = "list pagerduty services failed"
	listEscalationPoliciesFailedMsg  = "list escalation policies failed"
	getOnCallScheduleFailedMsg       = "get on-call schedule failed"
)

// FleetHandler serves the fleet incident and PagerDuty read-model HTTP routes
// (#12237). It is mounted separately from IncidentHandler so router wiring
// stays decoupled.
type FleetHandler struct {
	Store   FleetStore
	Profile querycontract.QueryProfile
}

// Mount registers the four fleet incident and PagerDuty read-model routes on mux.
func (h *FleetHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc(fleetIncidentsRoute, h.listIncidents)
	mux.HandleFunc(fleetPagerDutyServicesRoute, h.listPagerDutyServices)
	mux.HandleFunc(fleetEscalationPoliciesRoute, h.listEscalationPolicies)
	mux.HandleFunc(fleetOnCallScheduleRoute, h.getOnCallSchedule)
}

func (h *FleetHandler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *FleetHandler) gateFleet(w http.ResponseWriter, r *http.Request, capability, unavailableMsg string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented, unavailableMsg,
			querycontract.ErrorCodeUnsupportedCapability, capability, h.profile(),
			querycontract.RequiredProfile(capability),
		)
		return false
	}
	if h == nil || h.Store == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable, unavailableMsg,
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(),
			querycontract.RequiredProfile(capability),
		)
		return false
	}
	return true
}

func (h *FleetHandler) listIncidents(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(
		incidentHandlerTracer, r, telemetry.SpanQueryIncidentList, fleetIncidentsRoute, CapabilityListIncidents,
	)
	defer span.End()

	if !h.gateFleet(w, r, CapabilityListIncidents, fleetIncidentsUnavailableMessage) {
		return
	}
	limit, err := parseFleetLimit(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	match, err := parseFleetIncidentMatch(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var after *FleetIncidentKeyset
	if token := querycontract.QueryParam(r, "cursor"); token != "" {
		if after, err = decodeIncidentFleetCursor(token, match); err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	grant := fleetGrantFromRequest(r)
	truth := querycontract.BuildTruthEnvelope(
		h.profile(), CapabilityListIncidents, querycontract.TruthBasisRuntimeState,
		"resolved from the incidents_current read model in deterministic keyset order",
	)
	rows := []FleetIncidentRow{}
	if grant.empty() {
		truth = querycontract.BuildTruthEnvelope(
			h.profile(), CapabilityListIncidents, querycontract.TruthBasisNoBackendRead,
			"scoped token grants authorize no scopes; incident list is empty",
		)
	} else {
		rows, err = h.Store.ListIncidents(r.Context(), FleetIncidentFilter{
			Match: match,
			Grant: grant,
			After: after,
			Limit: limit + 1,
		})
		if err != nil {
			writeFleetReadFailure(w, r, err, CapabilityListIncidents, listIncidentsFailedMessage)
			return
		}
		if rows == nil {
			rows = []FleetIncidentRow{}
		}
	}

	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	body := map[string]any{
		"incidents": rows,
		"count":     len(rows),
		"limit":     limit,
		"truncated": truncated,
	}
	var nextCursor string
	if truncated && len(rows) > 0 {
		var err error
		nextCursor, err = encodeIncidentFleetCursor(match, rows[len(rows)-1].keyset())
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, listIncidentsFailedMessage)
			return
		}
		body["next_cursor"] = nextCursor
	}
	body["pagination"] = fleetCursorPagination(len(rows), limit, after != nil, truncated, nextCursor, truth)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *FleetHandler) listPagerDutyServices(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(
		incidentHandlerTracer, r, telemetry.SpanQueryPagerDutyServicesList, fleetPagerDutyServicesRoute, CapabilityListPagerDutyServices,
	)
	defer span.End()

	match := FleetEntityMatch{
		EntityKinds:        []string{FleetEntityKindService, FleetEntityKindBusinessService},
		Query:              querycontract.QueryParam(r, "q"),
		ServiceID:          querycontract.QueryParam(r, "service_id"),
		EscalationPolicyID: querycontract.QueryParam(r, "escalation_policy_id"),
		TeamID:             querycontract.QueryParam(r, "team_id"),
		ServiceType:        querycontract.QueryParam(r, "service_type"),
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
	}
	rows, limit, truncated, nextCursor, truth, ok := h.executeEntityBrowse(
		w, r, CapabilityListPagerDutyServices, match, listPagerDutyServicesFailedMsg,
		"resolved from pagerduty_entities_current (services and business services) in browse keyset order",
		"scoped token grants authorize no scopes; PagerDuty service list is empty",
	)
	if !ok {
		return
	}
	services := make([]FleetPagerDutyServiceRow, 0, len(rows))
	for _, row := range rows {
		services = append(services, projectPagerDutyServiceRow(row))
	}
	body := map[string]any{
		"services":   services,
		"count":      len(services),
		"limit":      limit,
		"truncated":  truncated,
		"pagination": fleetCursorPagination(len(services), limit, querycontract.QueryParam(r, "cursor") != "", truncated, nextCursor, truth),
	}
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *FleetHandler) listEscalationPolicies(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(
		incidentHandlerTracer, r, telemetry.SpanQueryPagerDutyEscalationPoliciesList, fleetEscalationPoliciesRoute, CapabilityListEscalationPolicies,
	)
	defer span.End()

	match := FleetEntityMatch{
		EntityKinds: []string{FleetEntityKindEscalationPolicy},
		Query:       querycontract.QueryParam(r, "q"),
		ServiceID:   querycontract.QueryParam(r, "service_id"),
		TeamID:      querycontract.QueryParam(r, "team_id"),
		ScopeID:     querycontract.QueryParam(r, "scope_id"),
	}
	rows, limit, truncated, nextCursor, truth, ok := h.executeEntityBrowse(
		w, r, CapabilityListEscalationPolicies, match, listEscalationPoliciesFailedMsg,
		"resolved from pagerduty_entities_current (escalation policies) in browse keyset order",
		"scoped token grants authorize no scopes; escalation policy list is empty",
	)
	if !ok {
		return
	}
	policies := make([]FleetEscalationPolicyRow, 0, len(rows))
	for _, row := range rows {
		policies = append(policies, projectEscalationPolicyRow(row))
	}
	body := map[string]any{
		"escalation_policies": policies,
		"count":               len(policies),
		"limit":               limit,
		"truncated":           truncated,
		"pagination":          fleetCursorPagination(len(policies), limit, querycontract.QueryParam(r, "cursor") != "", truncated, nextCursor, truth),
	}
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *FleetHandler) getOnCallSchedule(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(
		incidentHandlerTracer, r, telemetry.SpanQueryPagerDutyOnCallRead, fleetOnCallScheduleRoute, CapabilityGetOnCallSchedule,
	)
	defer span.End()

	match := FleetEntityMatch{
		EntityKinds:        []string{FleetEntityKindSchedule},
		Query:              querycontract.QueryParam(r, "q"),
		EntityID:           querycontract.QueryParam(r, "schedule_id"),
		EscalationPolicyID: querycontract.QueryParam(r, "escalation_policy_id"),
		ServiceID:          querycontract.QueryParam(r, "service_id"),
		TeamID:             querycontract.QueryParam(r, "team_id"),
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
	}
	rows, limit, truncated, nextCursor, truth, ok := h.executeEntityBrowse(
		w, r, CapabilityGetOnCallSchedule, match, getOnCallScheduleFailedMsg,
		"resolved from pagerduty_entities_current (on-call schedules with redacted responder display names/user IDs only) in browse keyset order",
		"scoped token grants authorize no scopes; on-call schedule list is empty",
	)
	if !ok {
		return
	}
	schedules := make([]FleetOnCallScheduleRow, 0, len(rows))
	for _, row := range rows {
		schedules = append(schedules, projectOnCallScheduleRow(row))
	}
	body := map[string]any{
		"schedules":  schedules,
		"count":      len(schedules),
		"limit":      limit,
		"truncated":  truncated,
		"pagination": fleetCursorPagination(len(schedules), limit, querycontract.QueryParam(r, "cursor") != "", truncated, nextCursor, truth),
	}
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func fleetCursorPagination(count, limit int, hasCursor, truncated bool, nextCursor string, truth *querycontract.TruthEnvelope) pagination.Metadata {
	var nextArgs map[string]any
	if nextCursor != "" {
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	if truth != nil && truth.Basis == querycontract.TruthBasisNoBackendRead {
		return pagination.CursorExact(0, limit, 0, hasCursor, false, nil, "")
	}
	return pagination.CursorLowerBound(count, limit, hasCursor, truncated, nextArgs, "")
}

func (h *FleetHandler) executeEntityBrowse(
	w http.ResponseWriter,
	r *http.Request,
	capability string,
	match FleetEntityMatch,
	failedMessage string,
	truthDetail string,
	emptyGrantDetail string,
) (rows []FleetEntityRow, limit int, truncated bool, nextCursor string, truth *querycontract.TruthEnvelope, ok bool) {
	if !h.gateFleet(w, r, capability, fleetPagerDutyUnavailableMessage) {
		return nil, 0, false, "", nil, false
	}
	var err error
	limit, err = parseFleetLimit(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return nil, 0, false, "", nil, false
	}
	if err = match.validate(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return nil, 0, false, "", nil, false
	}
	var after *FleetEntityKeyset
	if token := querycontract.QueryParam(r, "cursor"); token != "" {
		if after, err = decodeEntityFleetCursor(token, match); err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return nil, 0, false, "", nil, false
		}
	}

	grant := fleetGrantFromRequest(r)
	truth = querycontract.BuildTruthEnvelope(h.profile(), capability, querycontract.TruthBasisRuntimeState, truthDetail)
	rows = []FleetEntityRow{}
	if grant.empty() {
		truth = querycontract.BuildTruthEnvelope(h.profile(), capability, querycontract.TruthBasisNoBackendRead, emptyGrantDetail)
	} else {
		rows, err = h.Store.ListPagerDutyEntities(r.Context(), FleetEntityFilter{
			Match: match,
			Grant: grant,
			After: after,
			Limit: limit + 1,
		})
		if err != nil {
			writeFleetReadFailure(w, r, err, capability, failedMessage)
			return nil, 0, false, "", nil, false
		}
		if rows == nil {
			rows = []FleetEntityRow{}
		}
	}

	truncated = len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if truncated && len(rows) > 0 {
		nextCursor, err = encodeEntityFleetCursor(match, rows[len(rows)-1].keyset())
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, failedMessage)
			return nil, 0, false, "", nil, false
		}
	}
	return rows, limit, truncated, nextCursor, truth, true
}

func fleetGrantFromRequest(r *http.Request) FleetGrant {
	return FleetGrantFromAccess(querycontract.RepositoryAccessFilterFromContext(r.Context()))
}

func parseFleetLimit(r *http.Request) (int, error) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return FleetDefaultLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > FleetMaxLimit {
		return 0, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidFleetFilter, FleetMaxLimit)
	}
	return limit, nil
}

func parseFleetIncidentMatch(r *http.Request) (FleetIncidentMatch, error) {
	since, err := parseOptionalRFC3339(querycontract.QueryParam(r, "since"), "since")
	if err != nil {
		return FleetIncidentMatch{}, err
	}
	until, err := parseOptionalRFC3339(querycontract.QueryParam(r, "until"), "until")
	if err != nil {
		return FleetIncidentMatch{}, err
	}
	m := FleetIncidentMatch{
		Query:              querycontract.QueryParam(r, "q"),
		Provider:           strings.ToLower(querycontract.QueryParam(r, "provider")),
		Status:             querycontract.QueryParam(r, "status"),
		Severity:           querycontract.QueryParam(r, "severity"),
		Urgency:            querycontract.QueryParam(r, "urgency"),
		ServiceID:          querycontract.QueryParam(r, "service_id"),
		ServiceName:        querycontract.QueryParam(r, "service_name"),
		EscalationPolicyID: querycontract.QueryParam(r, "escalation_policy_id"),
		TeamID:             querycontract.QueryParam(r, "team_id"),
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
		Since:              since,
		Until:              until,
	}
	return m, m.validate()
}

func parseOptionalRFC3339(raw, field string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			utc := parsed.UTC()
			return &utc, nil
		}
	}
	return nil, fmt.Errorf("%w: %s must be RFC3339", errInvalidFleetFilter, field)
}

func writeFleetReadFailure(w http.ResponseWriter, r *http.Request, err error, capability, message string) {
	if errors.Is(err, errInvalidFleetFilter) {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if tracing.WriteGraphReadError(w, r, err, capability) {
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, message)
}
