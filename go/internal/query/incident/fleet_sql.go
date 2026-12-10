// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const fleetIncidentColumns = `scope_id, provider, incident_id, incident_number, title, status, severity, urgency,
       service_id, service_name, escalation_policy_id, escalation_policy_name,
       team_ids, team_names, alert_count, triggered_by_rule, sanitized_html_url,
       triggering_alerts::text, created_at, incident_updated_at, resolved_at, observed_at`

const fleetEntityColumns = `scope_id, entity_kind, entity_id, provider, name, description,
       service_id, service_name, escalation_policy_id, escalation_policy_name,
       vendor_id, vendor_name, service_type, supporting_service_id,
       team_ids, team_names, sanitized_html_url, metadata_summary::text, observed_at`

type fleetSQLArgs struct{ values []any }

func (a *fleetSQLArgs) add(v any) string {
	a.values = append(a.values, v)
	return fmt.Sprintf("$%d", len(a.values))
}

func fleetGrantPredicate(g FleetGrant, args *fleetSQLArgs) string {
	if g.AllScopes {
		return ""
	}
	return fmt.Sprintf("(scope_id = ANY(%s) OR scope_id = ANY(%s))",
		args.add(array.Of(g.AllowedRepositoryIDs)),
		args.add(array.Of(g.AllowedScopeIDs)),
	)
}

func fleetWhereClause(preds []string) string {
	if len(preds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(preds, "\n  AND ")
}

// BuildListIncidentsQuery returns the exact incidents_current list statement
// and bound arguments the store executes, so live EXPLAIN proofs plan the
// shipped SQL. Rows are ordered by (created_at DESC NULLS LAST, incident_id
// ASC, provider ASC, scope_id ASC) with deterministic NULL-safe keyset paging.
func BuildListIncidentsQuery(f FleetIncidentFilter) (string, []any, error) {
	if f.Limit <= 0 || f.Limit > FleetMaxLimit+1 {
		return "", nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidFleetFilter, FleetMaxLimit)
	}
	if err := f.Match.validate(); err != nil {
		return "", nil, err
	}
	args := &fleetSQLArgs{}
	var preds []string
	m := f.Match
	if m.Provider != "" {
		preds = append(preds, "provider = "+args.add(m.Provider))
	}
	if m.Status != "" {
		preds = append(preds, "status = "+args.add(m.Status))
	}
	if m.Severity != "" {
		preds = append(preds, "severity = "+args.add(m.Severity))
	}
	if m.Urgency != "" {
		preds = append(preds, "urgency = "+args.add(m.Urgency))
	}
	if m.ServiceID != "" {
		preds = append(preds, "service_id = "+args.add(m.ServiceID)+" AND service_id <> ''")
	}
	if ids := cleanFleetIDs(m.ServiceIDs); len(ids) > 0 {
		preds = append(preds, "service_id = ANY("+args.add(array.Of(ids))+") AND service_id <> ''")
	}
	if m.ServiceName != "" {
		preds = append(preds, "service_name = "+args.add(m.ServiceName)+" AND service_name <> ''")
	}
	if m.EscalationPolicyID != "" {
		preds = append(preds, "escalation_policy_id = "+args.add(m.EscalationPolicyID)+" AND escalation_policy_id <> ''")
	}
	if ids := cleanFleetIDs(m.EscalationPolicyIDs); len(ids) > 0 {
		preds = append(preds, "escalation_policy_id = ANY("+args.add(array.Of(ids))+") AND escalation_policy_id <> ''")
	}
	if m.TeamID != "" {
		preds = append(preds, "team_ids @> ARRAY["+args.add(m.TeamID)+"]::text[]")
	}
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if m.Query != "" {
		preds = append(preds, "title ILIKE "+args.add("%"+escapeFleetLikePattern(m.Query)+"%"))
	}
	if m.Since != nil {
		preds = append(preds, "created_at >= "+args.add(m.Since.UTC()))
	}
	if m.Until != nil {
		preds = append(preds, "created_at <= "+args.add(m.Until.UTC()))
	}
	if g := fleetGrantPredicate(f.Grant, args); g != "" {
		preds = append(preds, g)
	}
	const orderClause = "ORDER BY created_at DESC NULLS LAST, incident_id ASC, provider ASC, scope_id ASC"
	if f.After != nil && f.After.CreatedAt != nil {
		// Split non-NULL continuation into two seekable index-ordered arms so
		// PostgreSQL seeks directly to created_at <= $ts on
		// incidents_current_fleet_created_browse_idx instead of scanning from
		// the top of the index, while still preserving NULLS LAST ordering.
		tsParam := args.add(f.After.CreatedAt.UTC())
		idParam := args.add(f.After.IncidentID)
		provParam := args.add(f.After.Provider)
		scopeParam := args.add(f.After.ScopeID)
		limParam := args.add(f.Limit)

		arm1Preds := append(append([]string(nil), preds...),
			fmt.Sprintf("created_at <= %s", tsParam),
			fmt.Sprintf("(created_at < %s OR (created_at = %s AND (incident_id, provider, scope_id) > (%s, %s, %s)))",
				tsParam, tsParam, idParam, provParam, scopeParam),
		)
		arm2Preds := append(append([]string(nil), preds...), "created_at IS NULL")

		query := "(SELECT " + fleetIncidentColumns +
			"\nFROM incidents_current" +
			fleetWhereClause(arm1Preds) +
			"\n" + orderClause + "\nLIMIT " + limParam + ")" +
			"\nUNION ALL\n" +
			"(SELECT " + fleetIncidentColumns +
			"\nFROM incidents_current" +
			fleetWhereClause(arm2Preds) +
			"\n" + orderClause + "\nLIMIT " + limParam + ")" +
			"\n" + orderClause + "\nLIMIT " + limParam
		return query, args.values, nil
	}
	if f.After != nil {
		preds = append(preds, incidentNullKeysetPredicate(*f.After, args))
	}
	query := "SELECT " + fleetIncidentColumns +
		"\nFROM incidents_current" +
		fleetWhereClause(preds) +
		"\n" + orderClause + "\nLIMIT " +
		args.add(f.Limit)
	return query, args.values, nil
}

// incidentNullKeysetPredicate enforces strict keyset ordering inside the
// NULL created_at tail of (created_at DESC NULLS LAST, incident_id ASC,
// provider ASC, scope_id ASC).
func incidentNullKeysetPredicate(after FleetIncidentKeyset, args *fleetSQLArgs) string {
	idParam := args.add(after.IncidentID)
	provParam := args.add(after.Provider)
	scopeParam := args.add(after.ScopeID)
	return fmt.Sprintf("(created_at IS NULL AND (incident_id, provider, scope_id) > (%s, %s, %s))",
		idParam, provParam, scopeParam)
}

// BuildListPagerDutyEntitiesQuery returns the exact pagerduty_entities_current
// list statement and bound arguments the store executes, so live EXPLAIN proofs
// plan the shipped SQL. Rows are ordered by (entity_kind, name, entity_id,
// scope_id) matching pagerduty_entities_current_fleet_browse_idx.
func BuildListPagerDutyEntitiesQuery(f FleetEntityFilter) (string, []any, error) {
	if f.Limit <= 0 || f.Limit > FleetMaxLimit+1 {
		return "", nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidFleetFilter, FleetMaxLimit)
	}
	if err := f.Match.validate(); err != nil {
		return "", nil, err
	}
	args := &fleetSQLArgs{}
	var preds []string
	m := f.Match
	kinds := cleanFleetIDs(m.EntityKinds)
	if len(kinds) == 1 {
		preds = append(preds, "entity_kind = "+args.add(kinds[0]))
	} else {
		preds = append(preds, "entity_kind = ANY("+args.add(array.Of(kinds))+")")
	}

	scheduleOnly := len(kinds) == 1 && kinds[0] == FleetEntityKindSchedule
	policyOnly := len(kinds) == 1 && kinds[0] == FleetEntityKindEscalationPolicy

	if m.EntityID != "" {
		preds = append(preds, "entity_id = "+args.add(m.EntityID))
	}
	if ids := cleanFleetIDs(m.EntityIDs); len(ids) > 0 {
		preds = append(preds, "entity_id = ANY("+args.add(array.Of(ids))+")")
	}
	if m.Query != "" {
		preds = append(preds, "name ILIKE "+args.add("%"+escapeFleetLikePattern(m.Query)+"%"))
	}
	if m.ServiceID != "" {
		pred, err := entityServiceIDPredicate(m.ServiceID, scheduleOnly, policyOnly, args)
		if err != nil {
			return "", nil, err
		}
		preds = append(preds, pred)
	}
	if ids := cleanFleetIDs(m.ServiceIDs); len(ids) > 0 {
		preds = append(preds, "service_id = ANY("+args.add(array.Of(ids))+") AND service_id <> ''")
	}
	if m.EscalationPolicyID != "" {
		pred, err := entityEscalationPolicyPredicate(m.EscalationPolicyID, scheduleOnly, args)
		if err != nil {
			return "", nil, err
		}
		preds = append(preds, pred)
	}
	if ids := cleanFleetIDs(m.EscalationPolicyIDs); len(ids) > 0 {
		idParam := args.add(array.Of(ids))
		if scheduleOnly {
			preds = append(preds, fmt.Sprintf("((escalation_policy_id = ANY(%s) AND escalation_policy_id <> '') OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(COALESCE(metadata_summary->'escalation_policy_ids', '[]'::jsonb)) AS ep(id) WHERE ep.id = ANY(%s)))", idParam, idParam))
		} else {
			preds = append(preds, "escalation_policy_id = ANY("+idParam+") AND escalation_policy_id <> ''")
		}
	}
	if m.TeamID != "" {
		preds = append(preds, "team_ids @> ARRAY["+args.add(m.TeamID)+"]::text[]")
	}
	if m.ServiceType != "" {
		preds = append(preds, "service_type = "+args.add(m.ServiceType))
	}
	if m.ScopeID != "" {
		preds = append(preds, "scope_id = "+args.add(m.ScopeID))
	}
	if g := fleetGrantPredicate(f.Grant, args); g != "" {
		preds = append(preds, g)
	}
	if f.After != nil {
		preds = append(preds, fmt.Sprintf("(entity_kind, name, entity_id, scope_id) > (%s, %s, %s, %s)",
			args.add(f.After.EntityKind),
			args.add(f.After.Name),
			args.add(f.After.EntityID),
			args.add(f.After.ScopeID),
		))
	}
	query := "SELECT " + fleetEntityColumns +
		"\nFROM pagerduty_entities_current" +
		fleetWhereClause(preds) +
		"\nORDER BY entity_kind ASC, name ASC, entity_id ASC, scope_id ASC\nLIMIT " +
		args.add(f.Limit)
	return query, args.values, nil
}

func entityServiceIDPredicate(serviceID string, scheduleOnly, policyOnly bool, args *fleetSQLArgs) (string, error) {
	if scheduleOnly {
		svcParam := args.add(serviceID)
		return fmt.Sprintf(`EXISTS (
  SELECT 1
  FROM pagerduty_entities_current AS svc
  WHERE svc.scope_id = pagerduty_entities_current.scope_id
    AND svc.entity_kind IN ('service', 'business_service')
    AND svc.service_id = %s AND svc.service_id <> ''
    AND svc.escalation_policy_id <> ''
    AND (
      pagerduty_entities_current.escalation_policy_id = svc.escalation_policy_id
      OR COALESCE(pagerduty_entities_current.metadata_summary->'escalation_policy_ids', '[]'::jsonb) @> jsonb_build_array(svc.escalation_policy_id)
    )
)`, svcParam), nil
	}
	if policyOnly {
		svcParam := args.add(serviceID)
		raw, err := json.Marshal([]string{serviceID})
		if err != nil {
			return "", fmt.Errorf("encode service_id json filter: %w", err)
		}
		jsonParam := args.add(string(raw))
		return fmt.Sprintf(`((service_id = %s AND service_id <> '') OR COALESCE(metadata_summary->'service_ids', '[]'::jsonb) @> %s::jsonb OR EXISTS (
  SELECT 1
  FROM pagerduty_entities_current AS svc
  WHERE svc.scope_id = pagerduty_entities_current.scope_id
    AND svc.entity_kind IN ('service', 'business_service')
    AND svc.service_id = %s AND svc.service_id <> ''
    AND svc.escalation_policy_id = pagerduty_entities_current.entity_id
))`, svcParam, jsonParam, svcParam), nil
	}
	return "service_id = " + args.add(serviceID) + " AND service_id <> ''", nil
}

func entityEscalationPolicyPredicate(policyID string, scheduleOnly bool, args *fleetSQLArgs) (string, error) {
	if !scheduleOnly {
		return "escalation_policy_id = " + args.add(policyID) + " AND escalation_policy_id <> ''", nil
	}
	raw, err := json.Marshal([]string{policyID})
	if err != nil {
		return "", fmt.Errorf("encode escalation_policy_id json filter: %w", err)
	}
	return fmt.Sprintf("((escalation_policy_id = %s AND escalation_policy_id <> '') OR COALESCE(metadata_summary->'escalation_policy_ids', '[]'::jsonb) @> %s::jsonb)",
		args.add(policyID), args.add(string(raw))), nil
}
