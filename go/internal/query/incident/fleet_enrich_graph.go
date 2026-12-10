// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Anchored #12236 PagerDuty topology Cypher queries. Every statement anchors
// on a unique-constraint property and enforces the scope grant before LIMIT.
const (
	fleetBindRepoServicesCypher = `MATCH (r:Repository {id: $repo_id})<-[:OWNED_BY_REPO]-(s:PagerDutyService)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT s.uid AS service_uid, s.provider_id AS service_id
ORDER BY service_id
LIMIT $limit`

	fleetBindWorkloadServicesCypher = `MATCH (w:Workload {id: $workload_id})<-[:SUPPORTS_WORKLOAD]-(s:PagerDutyService)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT s.uid AS service_uid, s.provider_id AS service_id
ORDER BY service_id
LIMIT $limit`

	fleetBindServiceByUIDCypher = `MATCH (s:PagerDutyService {uid: $uid})
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT s.uid AS service_uid, s.provider_id AS service_id
ORDER BY service_id
LIMIT $limit`

	fleetBindIncidentServicesCypher = `MATCH (i:Incident {uid: $uid})-[:AFFECTS_SERVICE]->(s:PagerDutyService)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT s.uid AS service_uid, s.provider_id AS service_id
ORDER BY service_id
LIMIT $limit`

	fleetBindAlertRuleServicesCypher = `MATCH (a:AlertRule {uid: $uid})-[:PAGES_SERVICE]->(s:PagerDutyService)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT s.uid AS service_uid, s.provider_id AS service_id
ORDER BY service_id
LIMIT $limit`

	fleetBindEscalationPolicyByUIDCypher = `MATCH (ep:EscalationPolicy {uid: $uid})
WHERE $all_scopes OR coalesce(ep.scope_id, '') IN $grant_ids
OPTIONAL MATCH (s:PagerDutyService)-[:ESCALATES_VIA]->(ep)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT ep.uid AS policy_uid, ep.provider_id AS escalation_policy_id,
       s.uid AS service_uid, s.provider_id AS service_id
ORDER BY escalation_policy_id, service_id
LIMIT $limit`

	fleetBindScheduleByUIDCypher = `MATCH (sc:OnCallSchedule {uid: $uid})
WHERE $all_scopes OR coalesce(sc.scope_id, '') IN $grant_ids
OPTIONAL MATCH (ep:EscalationPolicy)-[:ROUTES_TO_SCHEDULE]->(sc)
WHERE $all_scopes OR coalesce(ep.scope_id, '') IN $grant_ids
OPTIONAL MATCH (s:PagerDutyService)-[:ESCALATES_VIA]->(ep)
WHERE $all_scopes OR coalesce(s.scope_id, '') IN $grant_ids
RETURN DISTINCT sc.provider_id AS schedule_id,
       ep.uid AS policy_uid, ep.provider_id AS escalation_policy_id,
       s.uid AS service_uid, s.provider_id AS service_id
ORDER BY schedule_id, escalation_policy_id, service_id
LIMIT $limit`

	fleetExpandEscalationPoliciesCypher = `UNWIND $service_uids AS suid
MATCH (s:PagerDutyService {uid: suid})-[:ESCALATES_VIA]->(ep:EscalationPolicy)
WHERE $all_scopes OR coalesce(ep.scope_id, '') IN $grant_ids
RETURN DISTINCT ep.uid AS policy_uid, ep.provider_id AS escalation_policy_id
ORDER BY escalation_policy_id
LIMIT $limit`

	fleetExpandSchedulesCypher = `UNWIND $policy_uids AS puid
MATCH (ep:EscalationPolicy {uid: puid})-[:ROUTES_TO_SCHEDULE]->(sc:OnCallSchedule)
WHERE $all_scopes OR coalesce(sc.scope_id, '') IN $grant_ids
RETURN DISTINCT sc.provider_id AS schedule_id
ORDER BY schedule_id
LIMIT $limit`
)

type fleetGraphBinding struct {
	ServiceUIDs         []string
	ServiceIDs          []string
	PolicyUIDs          []string
	EscalationPolicyIDs []string
	ScheduleIDs         []string
	Truncated           bool
}

func (b fleetGraphBinding) empty() bool {
	return len(b.ServiceIDs) == 0 && len(b.EscalationPolicyIDs) == 0 && len(b.ScheduleIDs) == 0
}

func (e FleetEnricher) enrichFromTargetServices(ctx context.Context, cypher, uid string, grant FleetGrant, op string) (FleetEnrichmentSection, error) {
	binding, err := e.bindServices(ctx, cypher, map[string]any{"uid": uid}, grant, op)
	if err != nil {
		return newFleetEnrichmentSection(FleetSectionReadFailed), err
	}
	if binding.empty() {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	if err := e.expandRouting(ctx, &binding, grant); err != nil {
		section := newFleetEnrichmentSection(FleetSectionReadFailed)
		section.BindingTruncated = binding.Truncated
		return section, err
	}
	return e.hydrateBound(ctx, binding, grant)
}

func (e FleetEnricher) enrichFromPolicyOrSchedule(ctx context.Context, cypher, uid string, grant FleetGrant, op string) (FleetEnrichmentSection, error) {
	params := grant.graphParams(map[string]any{
		"uid":   uid,
		"limit": FleetBindingMaxEntities + 1,
	})
	rows, err := e.Graph.Run(ctx, cypher, params)
	if err != nil {
		return newFleetEnrichmentSection(FleetSectionReadFailed), fmt.Errorf("%s: %w", op, err)
	}
	binding := fleetGraphBinding{}
	if len(rows) > FleetBindingMaxEntities {
		binding.Truncated = true
		rows = rows[:FleetBindingMaxEntities]
	}
	for _, row := range rows {
		if v := fleetGraphString(row["service_uid"]); v != "" {
			binding.ServiceUIDs = append(binding.ServiceUIDs, v)
		}
		if v := fleetGraphString(row["service_id"]); v != "" {
			binding.ServiceIDs = append(binding.ServiceIDs, v)
		}
		if v := fleetGraphString(row["policy_uid"]); v != "" {
			binding.PolicyUIDs = append(binding.PolicyUIDs, v)
		}
		if v := fleetGraphString(row["escalation_policy_id"]); v != "" {
			binding.EscalationPolicyIDs = append(binding.EscalationPolicyIDs, v)
		}
		if v := fleetGraphString(row["schedule_id"]); v != "" {
			binding.ScheduleIDs = append(binding.ScheduleIDs, v)
		}
	}
	binding.ServiceUIDs = cleanFleetIDs(binding.ServiceUIDs)
	binding.ServiceIDs = cleanFleetIDs(binding.ServiceIDs)
	binding.PolicyUIDs = cleanFleetIDs(binding.PolicyUIDs)
	binding.EscalationPolicyIDs = cleanFleetIDs(binding.EscalationPolicyIDs)
	binding.ScheduleIDs = cleanFleetIDs(binding.ScheduleIDs)
	if binding.empty() {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	if err := e.expandRouting(ctx, &binding, grant); err != nil {
		section := newFleetEnrichmentSection(FleetSectionReadFailed)
		section.BindingTruncated = binding.Truncated
		return section, err
	}
	return e.hydrateBound(ctx, binding, grant)
}

func (e FleetEnricher) bindServices(ctx context.Context, cypher string, baseParams map[string]any, grant FleetGrant, op string) (fleetGraphBinding, error) {
	params := grant.graphParams(baseParams)
	params["limit"] = FleetBindingMaxEntities + 1
	rows, err := e.Graph.Run(ctx, cypher, params)
	if err != nil {
		return fleetGraphBinding{}, fmt.Errorf("%s: %w", op, err)
	}
	binding := fleetGraphBinding{}
	if len(rows) > FleetBindingMaxEntities {
		binding.Truncated = true
		rows = rows[:FleetBindingMaxEntities]
	}
	for _, row := range rows {
		if uid := fleetGraphString(row["service_uid"]); uid != "" {
			binding.ServiceUIDs = append(binding.ServiceUIDs, uid)
		}
		if sid := fleetGraphString(row["service_id"]); sid != "" {
			binding.ServiceIDs = append(binding.ServiceIDs, sid)
		}
	}
	binding.ServiceUIDs = cleanFleetIDs(binding.ServiceUIDs)
	binding.ServiceIDs = cleanFleetIDs(binding.ServiceIDs)
	return binding, nil
}

func (e FleetEnricher) expandRouting(ctx context.Context, binding *fleetGraphBinding, grant FleetGrant) error {
	if e.Graph == nil {
		return nil
	}
	if len(binding.ServiceUIDs) > 0 {
		rows, err := e.Graph.Run(ctx, fleetExpandEscalationPoliciesCypher, grant.graphParams(map[string]any{
			"service_uids": binding.ServiceUIDs,
			"limit":        FleetBindingMaxEntities + 1,
		}))
		if err != nil {
			return fmt.Errorf("expand pagerduty escalation policies: %w", err)
		}
		if len(rows) > FleetBindingMaxEntities {
			binding.Truncated = true
			rows = rows[:FleetBindingMaxEntities]
		}
		for _, row := range rows {
			if puid := fleetGraphString(row["policy_uid"]); puid != "" {
				binding.PolicyUIDs = append(binding.PolicyUIDs, puid)
			}
			if pid := fleetGraphString(row["escalation_policy_id"]); pid != "" {
				binding.EscalationPolicyIDs = append(binding.EscalationPolicyIDs, pid)
			}
		}
		binding.PolicyUIDs = cleanFleetIDs(binding.PolicyUIDs)
		binding.EscalationPolicyIDs = cleanFleetIDs(binding.EscalationPolicyIDs)
	}
	if len(binding.PolicyUIDs) > 0 {
		rows, err := e.Graph.Run(ctx, fleetExpandSchedulesCypher, grant.graphParams(map[string]any{
			"policy_uids": binding.PolicyUIDs,
			"limit":       FleetBindingMaxEntities + 1,
		}))
		if err != nil {
			return fmt.Errorf("expand pagerduty on-call schedules: %w", err)
		}
		if len(rows) > FleetBindingMaxEntities {
			binding.Truncated = true
			rows = rows[:FleetBindingMaxEntities]
		}
		for _, row := range rows {
			if sid := fleetGraphString(row["schedule_id"]); sid != "" {
				binding.ScheduleIDs = append(binding.ScheduleIDs, sid)
			}
		}
		binding.ScheduleIDs = cleanFleetIDs(binding.ScheduleIDs)
	}
	return nil
}

func fleetPagerDutyNodeUID(label, providerID string) string {
	sum := sha256.Sum256([]byte(label + "|pagerduty|" + strings.TrimSpace(providerID)))
	return hex.EncodeToString(sum[:])
}

func fleetGraphString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}
