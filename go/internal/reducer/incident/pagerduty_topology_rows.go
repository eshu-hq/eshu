// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
)

// PagerDuty topology labels (#12236), mirroring the writer vocabulary in
// go/internal/storage/cypher/edge/writer.
const (
	topologyLabelPagerDutyService  = "PagerDutyService"
	topologyLabelEscalationPolicy  = "EscalationPolicy"
	topologyLabelOnCallSchedule    = "OnCallSchedule"
	topologyLabelIncident          = "Incident"
	topologyLabelAlertRule         = "AlertRule"
	topologyEvidenceSourcePagerDty = "reducer/pagerduty-topology"
)

// pagerdutyTopologyTally counts extracted rows and fail-closed outcomes.
type pagerdutyTopologyTally struct {
	nodes     map[string]int
	edges     map[string]int
	ambiguous int
	skipped   int
}

// pagerdutyConflictExemptKeys mirrors the obscoverage exemptions:
// per-fact provenance and volatile state never make two rows for one uid
// conflict. Bridge ambiguity on edge-only keys is decided per-edge at
// finalize, not by dropping the node.
var pagerdutyConflictExemptKeys = map[string]struct{}{
	"source_fact_id": {},
	"status":         {},
	"severity":       {},
	"state":          {},
	"urgency":        {},
}

// pagerdutyRowsConflict reports whether two rows for one uid contradict
// each other on any shared identity property, mirroring the obscoverage
// accumulator rule (see pagerdutyConflictExemptKeys). An empty string
// value is absence, never a conflicting claim. Two facts naming the same
// provider object with contradictory identity properties prove neither
// identity, so the node and its edges fail closed.
func pagerdutyRowsConflict(a, b map[string]any) bool {
	for key, av := range a {
		if _, exempt := pagerdutyConflictExemptKeys[key]; exempt {
			continue
		}
		bv, present := b[key]
		if !present {
			continue
		}
		as, aok := av.(string)
		bs, bok := bv.(string)
		if aok && bok {
			if as != "" && bs != "" && as != bs {
				return true
			}
			continue
		}
		if av != bv {
			return true
		}
	}
	return false
}

// normalizeTopologyProvider normalizes an incident-routing provider token and
// defaults blank providers to "pagerduty" so legacy PagerDuty UIDs remain
// byte-identical while multi-provider facts stay isolated per provider.
func normalizeTopologyProvider(provider string) string {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	if normalized == "" {
		return "pagerduty"
	}
	return normalized
}

// pagerdutyNodeUID derives the stable graph uid for one incident-routing
// topology node from its label, normalized provider, and exact provider ID.
// Blank providers default to "pagerduty" so existing PagerDuty UIDs remain
// byte-identical, while non-PagerDuty providers sharing the same provider ID
// produce distinct UIDs.
func pagerdutyNodeUID(label, provider, providerID string) string {
	sum := sha256.Sum256([]byte(label + "|" + normalizeTopologyProvider(provider) + "|" + strings.TrimSpace(providerID)))
	return hex.EncodeToString(sum[:])
}

// ExtractPagerDutyTopologyRows builds the #12236 PagerDuty topology node and
// bridge rows for one scope generation. Node and intra-PagerDuty edges come
// from the raw observed PagerDuty and incident facts by exact provider ID;
// the Repository and Workload bridges come only from exact
// declared/applied/observed routing convergence (the same eligibility
// ExtractIncidentRoutingEvidenceRows enforces), keyed on the declared
// evidence's exact repository ID. Node rows carry only sanitized structural
// identifiers: names, statuses, provider IDs, and sanitized URLs — never
// on-call contact details, routing keys, or integration secrets.
func ExtractPagerDutyTopologyRows(
	inputs []IncidentRoutingEvidenceInput,
	rawFacts []facts.Envelope,
) ([]map[string]any, []map[string]any, pagerdutyTopologyTally, []decode.QuarantinedFact, error) {
	tally := pagerdutyTopologyTally{nodes: map[string]int{}, edges: map[string]int{}}
	byUID := map[string]map[string]any{}
	conflict := map[string]struct{}{}
	multi := map[string]map[string]struct{}{}
	var candidateEdges []map[string]any
	var quarantined []decode.QuarantinedFact

	addNode := func(row map[string]any) bool {
		uid, _ := row["uid"].(string)
		if uid == "" {
			tally.skipped++
			return false
		}
		if _, bad := conflict[uid]; bad {
			return false
		}
		if existing, ok := byUID[uid]; ok {
			if pagerdutyRowsConflict(existing, row) {
				delete(byUID, uid)
				conflict[uid] = struct{}{}
				tally.ambiguous++
				return false
			}
			// Merge: fill empty stored values from the duplicate so
			// later rows compare against the union of claims. An exempt
			// volatile key with two distinct values claims no single
			// stored value, rather than first-fact-wins.
			if multi[uid] == nil {
				multi[uid] = map[string]struct{}{}
			}
			for key, value := range row {
				if _, isMulti := multi[uid][key]; isMulti {
					existing[key] = ""
					continue
				}
				if _, exempt := pagerdutyConflictExemptKeys[key]; exempt && key != "source_fact_id" {
					current, _ := existing[key].(string)
					next, _ := value.(string)
					if current != "" && next != "" && current != next {
						multi[uid][key] = struct{}{}
						existing[key] = ""
						continue
					}
				}
				if current, present := existing[key]; !present || current == "" {
					existing[key] = value
				}
			}
			return true
		}
		byUID[uid] = row
		return true
	}
	quarantine := func(env facts.Envelope, err error) error {
		q, isQuarantined, fatal := decode.PartitionDecodeFailures(env, err)
		if fatal != nil {
			return fatal
		}
		if isQuarantined {
			quarantined = append(quarantined, q)
		}
		return nil
	}

	for _, env := range rawFacts {
		if env.IsTombstone {
			continue
		}
		var err error
		switch env.FactKind {
		case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
			factsincident.IncidentRoutingObservedServiceFactKind:
			err = extractPagerDutyService(env, addNode, &candidateEdges, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
			factsincident.IncidentRoutingObservedEscalationPolicyFactKind:
			err = extractEscalationPolicy(env, addNode, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind,
			factsincident.IncidentRoutingObservedScheduleFactKind:
			err = extractOnCallSchedule(env, addNode, &candidateEdges, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
			factsincident.IncidentRoutingObservedServiceDependencyFactKind:
			err = extractServiceDependency(env, &candidateEdges, &tally)
		case factsincident.IncidentRecordFactKind:
			err = extractIncidentRecord(env, addNode, &candidateEdges, &tally)
		default:
			continue
		}
		if err != nil {
			if qerr := quarantine(env, err); qerr != nil {
				return nil, nil, tally, nil, qerr
			}
		}
	}

	extractRepositoryBridges(inputs, &candidateEdges)

	nodes := make([]map[string]any, 0, len(byUID))
	for _, row := range byUID {
		nodes = append(nodes, row)
		tally.nodes[row["label"].(string)]++
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i]["uid"].(string) < nodes[j]["uid"].(string) })

	ambiguous := ambiguousPagerDutyEdgeGroups(candidateEdges, byUID, &tally)
	cleanPages := cleanPagerDutyDerivedPages(candidateEdges, byUID)
	edges := make([]map[string]any, 0, len(candidateEdges))
	seen := map[string]struct{}{}
	for _, edge := range candidateEdges {
		if sourceUID, _ := edge["source_uid"].(string); sourceUID != "" {
			if _, ok := byUID[sourceUID]; !ok {
				tally.skipped++
				continue
			}
		}
		if _, bad := ambiguous[pagerdutyEdgeGroupKey(edge)]; bad {
			continue
		}
		if edge["relationship_type"] == "PAGES_SERVICE" {
			if _, clean := cleanPages[pagerdutyPageKey(edge)]; !clean {
				continue
			}
		}
		if edge["relationship_type"] == "SUPPORTS_WORKLOAD" {
			ownedGroup := payload.AnyToString(edge["source_uid"]) + "|OWNED_BY_REPO"
			if _, bad := ambiguous[ownedGroup]; bad {
				continue
			}
		}
		switch edge["target_label"] {
		case topologyLabelPagerDutyService, topologyLabelEscalationPolicy, topologyLabelOnCallSchedule:
			// UID-keyed intra-PagerDuty targets must exist in this
			// generation; PAGES_SERVICE targets by provider_id instead and
			// is resolved by the writer's guarded MATCH.
			if edge["relationship_type"] != "PAGES_SERVICE" {
				if _, ok := byUID[edge["target_key"].(string)]; !ok {
					tally.skipped++
					continue
				}
			}
		}
		key := pagerdutyEdgeKey(edge)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		edges = append(edges, edge)
	}
	for _, edge := range edges {
		tally.edges[edge["relationship_type"].(string)]++
	}
	sort.Slice(edges, func(i, j int) bool { return pagerdutyEdgeKey(edges[i]) < pagerdutyEdgeKey(edges[j]) })
	return nodes, edges, tally, quarantined, nil
}

// extractPagerDutyService handles one observed_pagerduty_service or
// vendor-neutral observed_service fact.
func extractPagerDutyService(env facts.Envelope, addNode func(map[string]any) bool, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	var (
		v   incidentv1.ObservedPagerDutyService
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedServiceFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedService(env)
		v, err = incidentv1.ObservedPagerDutyService(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyService(env)
	}
	if err != nil {
		return err
	}
	if (v.Deleted != nil && *v.Deleted) || strings.EqualFold(strings.TrimSpace(v.Outcome), "rejected") {
		tally.skipped++
		return nil
	}
	serviceID := payload.FirstNonBlank(strings.TrimSpace(v.ServiceID), strings.TrimSpace(v.ProviderObjectID))
	if serviceID == "" {
		tally.skipped++
		return nil
	}
	provider := normalizeTopologyProvider(v.Provider)
	name := payload.FirstNonBlank(derefIncident(v.Name), serviceID)
	uid := pagerdutyNodeUID(topologyLabelPagerDutyService, provider, serviceID)
	if !addNode(map[string]any{
		"label": topologyLabelPagerDutyService, "uid": uid,
		"name": name, "provider": provider,
		"provider_id": serviceID, "provider_uid": serviceID,
		"status":         derefIncident(v.Status),
		"service_type":   derefIncident(v.ServiceType),
		"sanitized_url":  payload.FirstNonBlank(derefIncident(v.SanitizedHTMLURL), derefIncident(v.SourceURL)),
		"source_fact_id": env.FactID,
	}) {
		return nil
	}
	if policyID := payload.FirstNonBlank(derefIncident(v.EscalationPolicyID), derefIncident(v.EscalationPolicyReference)); policyID != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": "ESCALATES_VIA",
			"source_label":      topologyLabelPagerDutyService,
			"target_label":      topologyLabelEscalationPolicy,
			"source_uid":        uid,
			"target_key":        pagerdutyNodeUID(topologyLabelEscalationPolicy, provider, policyID),
			"resolution_method": "exact_escalation_policy_id",
		})
	}
	return nil
}

// extractEscalationPolicy handles one observed_pagerduty_escalation_policy or
// vendor-neutral observed_escalation_policy fact.
func extractEscalationPolicy(env facts.Envelope, addNode func(map[string]any) bool, tally *pagerdutyTopologyTally) error {
	var (
		v   incidentv1.ObservedPagerDutyEscalationPolicy
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedEscalationPolicyFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedEscalationPolicy(env)
		v, err = incidentv1.ObservedPagerDutyEscalationPolicy(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env)
	}
	if err != nil {
		return err
	}
	policyID := strings.TrimSpace(v.PolicyID)
	if policyID == "" {
		tally.skipped++
		return nil
	}
	provider := normalizeTopologyProvider(v.Provider)
	addNode(map[string]any{
		"label":       topologyLabelEscalationPolicy,
		"uid":         pagerdutyNodeUID(topologyLabelEscalationPolicy, provider, policyID),
		"name":        payload.FirstNonBlank(derefIncident(v.Name), policyID),
		"provider":    provider,
		"provider_id": policyID, "provider_uid": policyID,
		"sanitized_url":  derefIncident(v.SanitizedHTMLURL),
		"source_fact_id": env.FactID,
	})
	return nil
}

// extractOnCallSchedule handles one observed_pagerduty_schedule or
// vendor-neutral observed_schedule fact. Only the schedule identity and its
// escalation policy references are read; the current on-call roster (names,
// emails) is never copied into a row.
func extractOnCallSchedule(env facts.Envelope, addNode func(map[string]any) bool, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	var (
		v   incidentv1.ObservedPagerDutySchedule
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedScheduleFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedSchedule(env)
		v, err = incidentv1.ObservedPagerDutySchedule(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutySchedule(env)
	}
	if err != nil {
		return err
	}
	scheduleID := strings.TrimSpace(v.ScheduleID)
	if scheduleID == "" {
		tally.skipped++
		return nil
	}
	provider := normalizeTopologyProvider(v.Provider)
	uid := pagerdutyNodeUID(topologyLabelOnCallSchedule, provider, scheduleID)
	if !addNode(map[string]any{
		"label": topologyLabelOnCallSchedule, "uid": uid,
		"name":        payload.FirstNonBlank(derefIncident(v.Name), scheduleID),
		"provider":    provider,
		"provider_id": scheduleID, "provider_uid": scheduleID,
		"time_zone":      derefIncident(v.TimeZone),
		"sanitized_url":  derefIncident(v.SanitizedHTMLURL),
		"source_fact_id": env.FactID,
	}) {
		return nil
	}
	for _, policyID := range v.EscalationPolicyIDs {
		policyID = strings.TrimSpace(policyID)
		if policyID == "" {
			continue
		}
		*edges = append(*edges, map[string]any{
			"relationship_type": "ROUTES_TO_SCHEDULE",
			"source_label":      topologyLabelEscalationPolicy,
			"target_label":      topologyLabelOnCallSchedule,
			"source_uid":        pagerdutyNodeUID(topologyLabelEscalationPolicy, provider, policyID),
			"target_key":        uid,
			"resolution_method": "exact_schedule_escalation_policy_id",
		})
	}
	return nil
}

// extractServiceDependency handles one observed service-dependency fact.
func extractServiceDependency(env facts.Envelope, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	var (
		v   incidentv1.ObservedPagerDutyServiceDependency
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedServiceDependencyFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedServiceDependency(env)
		v, err = incidentv1.ObservedPagerDutyServiceDependency(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyServiceDependency(env)
	}
	if err != nil {
		return err
	}
	dependent := strings.TrimSpace(v.DependentServiceID)
	supporting := strings.TrimSpace(v.SupportingServiceID)
	if dependent == "" || supporting == "" {
		tally.skipped++
		return nil
	}
	provider := normalizeTopologyProvider(v.Provider)
	*edges = append(*edges, map[string]any{
		"relationship_type": "DEPENDS_ON_SERVICE",
		"source_label":      topologyLabelPagerDutyService,
		"target_label":      topologyLabelPagerDutyService,
		"source_uid":        pagerdutyNodeUID(topologyLabelPagerDutyService, provider, dependent),
		"target_key":        pagerdutyNodeUID(topologyLabelPagerDutyService, provider, supporting),
		"resolution_method": "exact_dependency_service_ids",
	})
	return nil
}

// extractIncidentRecord handles one incident.record fact: an Incident node,
// AFFECTS_SERVICE to its exact service, and — when the record names the
// triggering rule — TRIGGERED_BY_RULE plus the rule-to-service PAGES_SERVICE
// bridge. The incident record is itself the corroboration for PAGES_SERVICE:
// the rule it names fired an incident on that exact service.
func extractIncidentRecord(env facts.Envelope, addNode func(map[string]any) bool, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	v, err := schema.DecodeIncidentRecord(env)
	if err != nil {
		return err
	}
	incidentID := strings.TrimSpace(v.ProviderIncidentID)
	if incidentID == "" {
		tally.skipped++
		return nil
	}
	serviceID := derefIncident(v.ServiceID)
	if v.Service != nil {
		serviceID = payload.FirstNonBlank(serviceID, derefIncident(v.Service.ID))
	}
	provider := normalizeTopologyProvider(v.Provider)
	uid := pagerdutyNodeUID(topologyLabelIncident, provider, incidentID)
	severity := derefIncident(v.Urgency)
	if v.Priority != nil && derefIncident(v.Priority.Summary) != "" {
		severity = derefIncident(v.Priority.Summary)
	}
	if !addNode(map[string]any{
		"label": topologyLabelIncident, "uid": uid,
		"name":        payload.FirstNonBlank(derefIncident(v.Title), incidentID),
		"title":       derefIncident(v.Title),
		"provider":    provider,
		"provider_id": incidentID, "provider_uid": incidentID,
		"status":         derefIncident(v.Status),
		"severity":       severity,
		"urgency":        derefIncident(v.Urgency),
		"service_id":     serviceID,
		"sanitized_url":  payload.FirstNonBlank(derefIncident(v.SanitizedHTMLURL), derefIncident(v.SourceURL)),
		"source_fact_id": env.FactID,
	}) {
		return nil
	}
	ruleName := strings.TrimSpace(derefIncident(v.TriggeredByRule))
	if serviceID != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": "AFFECTS_SERVICE",
			"source_label":      topologyLabelIncident,
			"target_label":      topologyLabelPagerDutyService,
			"source_uid":        uid,
			"target_key":        pagerdutyNodeUID(topologyLabelPagerDutyService, provider, serviceID),
			"resolution_method": "exact_incident_service_id",
		})
	}
	if ruleName != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": "TRIGGERED_BY_RULE",
			"source_label":      topologyLabelIncident,
			"target_label":      topologyLabelAlertRule,
			"source_uid":        uid,
			"target_key":        ruleName,
			"resolution_method": "exact_triggered_rule_name_unique",
		})
		if serviceID != "" {
			*edges = append(*edges, map[string]any{
				"relationship_type": "PAGES_SERVICE",
				"source_label":      topologyLabelAlertRule,
				"target_label":      topologyLabelPagerDutyService,
				"source_match_kind": "name",
				"source_key":        ruleName,
				"target_key":        serviceID,
				"resolution_method": "incident_trigger_exact_rule_name_and_service_id",
			})
		}
	}
	return nil
}

// derefIncident returns the pointed-to string or "" when nil.
func derefIncident(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
