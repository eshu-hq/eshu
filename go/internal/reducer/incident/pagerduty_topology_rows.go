// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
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

// PagerDutyTopologyEvidenceSource returns the evidence-source string for
// reducer-owned PagerDuty topology nodes and bridges.
func PagerDutyTopologyEvidenceSource() string { return topologyEvidenceSourcePagerDty }

// pagerdutyTopologyTally counts extracted rows and fail-closed outcomes.
type pagerdutyTopologyTally struct {
	nodes     map[string]int
	edges     map[string]int
	ambiguous int
	skipped   int
}

// pagerdutyNodeUID derives the stable graph uid for one PagerDuty topology
// node from its label and exact provider ID. Provider IDs are globally
// unique inside one PagerDuty account, so the same service converges on one
// node across scopes and generations.
// pagerdutyRowsConflict reports whether two rows for one uid contradict
// each other on any shared property, mirroring the obscoverage accumulator
// rule: source_fact_id is per-fact provenance, not identity, and an empty
// string value is absence, never a conflicting claim. Two facts naming the
// same provider object with contradictory bridge-relevant properties prove
// neither identity, so the node and its edges fail closed.
func pagerdutyRowsConflict(a, b map[string]any) bool {
	for key, av := range a {
		if key == "source_fact_id" {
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

func pagerdutyNodeUID(label, providerID string) string {
	sum := sha256.Sum256([]byte(label + "|pagerduty|" + strings.TrimSpace(providerID)))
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
) ([]map[string]any, []map[string]any, pagerdutyTopologyTally, []factdecode.QuarantinedFact, error) {
	tally := pagerdutyTopologyTally{nodes: map[string]int{}, edges: map[string]int{}}
	byUID := map[string]map[string]any{}
	conflict := map[string]struct{}{}
	var candidateEdges []map[string]any
	var quarantined []factdecode.QuarantinedFact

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
			return true
		}
		byUID[uid] = row
		return true
	}
	quarantine := func(env facts.Envelope, err error) error {
		q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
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
		case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind:
			err = extractPagerDutyService(env, addNode, &candidateEdges, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind:
			err = extractEscalationPolicy(env, addNode, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind:
			err = extractOnCallSchedule(env, addNode, &candidateEdges, &tally)
		case factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind:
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

	edges := make([]map[string]any, 0, len(candidateEdges))
	seen := map[string]struct{}{}
	for _, edge := range candidateEdges {
		if sourceUID, _ := edge["source_uid"].(string); sourceUID != "" {
			if _, ok := byUID[sourceUID]; !ok {
				tally.skipped++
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
		tally.edges[edge["relationship_type"].(string)]++
	}
	sort.Slice(edges, func(i, j int) bool { return pagerdutyEdgeKey(edges[i]) < pagerdutyEdgeKey(edges[j]) })
	return nodes, edges, tally, quarantined, nil
}

// pagerdutyEdgeKey renders one edge row's identity for dedupe and sorting.
func pagerdutyEdgeKey(edge map[string]any) string {
	parts := []string{"relationship_type", "source_label", "target_label", "source_uid", "source_key", "target_key", "repo_id"}
	out := make([]string, 0, len(parts))
	for _, key := range parts {
		out = append(out, payloadcore.AnyToString(edge[key]))
	}
	return strings.Join(out, "|")
}

// extractPagerDutyService handles one observed_pagerduty_service fact.
func extractPagerDutyService(env facts.Envelope, addNode func(map[string]any) bool, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyService(env)
	if err != nil {
		return err
	}
	if (v.Deleted != nil && *v.Deleted) || strings.EqualFold(strings.TrimSpace(v.Outcome), "rejected") {
		tally.skipped++
		return nil
	}
	serviceID := payloadcore.FirstNonBlank(strings.TrimSpace(v.ServiceID), strings.TrimSpace(v.ProviderObjectID))
	if serviceID == "" {
		tally.skipped++
		return nil
	}
	name := payloadcore.FirstNonBlank(derefIncident(v.Name), serviceID)
	uid := pagerdutyNodeUID(topologyLabelPagerDutyService, serviceID)
	if !addNode(map[string]any{
		"label": topologyLabelPagerDutyService, "uid": uid,
		"name": name, "provider": payloadcore.FirstNonBlank(v.Provider, "pagerduty"),
		"provider_id": serviceID, "provider_uid": serviceID,
		"status":         derefIncident(v.Status),
		"service_type":   derefIncident(v.ServiceType),
		"sanitized_url":  payloadcore.FirstNonBlank(derefIncident(v.SanitizedHTMLURL), derefIncident(v.SourceURL)),
		"source_fact_id": env.FactID,
	}) {
		return nil
	}
	if policyID := payloadcore.FirstNonBlank(derefIncident(v.EscalationPolicyID), derefIncident(v.EscalationPolicyReference)); policyID != "" {
		*edges = append(*edges, map[string]any{
			"relationship_type": "ESCALATES_VIA",
			"source_label":      topologyLabelPagerDutyService,
			"target_label":      topologyLabelEscalationPolicy,
			"source_uid":        uid,
			"target_key":        pagerdutyNodeUID(topologyLabelEscalationPolicy, policyID),
			"resolution_method": "exact_escalation_policy_id",
		})
	}
	return nil
}

// extractEscalationPolicy handles one observed_pagerduty_escalation_policy.
func extractEscalationPolicy(env facts.Envelope, addNode func(map[string]any) bool, tally *pagerdutyTopologyTally) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env)
	if err != nil {
		return err
	}
	policyID := strings.TrimSpace(v.PolicyID)
	if policyID == "" {
		tally.skipped++
		return nil
	}
	addNode(map[string]any{
		"label":       topologyLabelEscalationPolicy,
		"uid":         pagerdutyNodeUID(topologyLabelEscalationPolicy, policyID),
		"name":        payloadcore.FirstNonBlank(derefIncident(v.Name), policyID),
		"provider":    payloadcore.FirstNonBlank(v.Provider, "pagerduty"),
		"provider_id": policyID, "provider_uid": policyID,
		"sanitized_url":  derefIncident(v.SanitizedHTMLURL),
		"source_fact_id": env.FactID,
	})
	return nil
}

// extractOnCallSchedule handles one observed_pagerduty_schedule fact. Only
// the schedule identity and its escalation policy references are read; the
// current on-call roster (names, emails) is never copied into a row.
func extractOnCallSchedule(env facts.Envelope, addNode func(map[string]any) bool, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutySchedule(env)
	if err != nil {
		return err
	}
	scheduleID := strings.TrimSpace(v.ScheduleID)
	if scheduleID == "" {
		tally.skipped++
		return nil
	}
	uid := pagerdutyNodeUID(topologyLabelOnCallSchedule, scheduleID)
	if !addNode(map[string]any{
		"label": topologyLabelOnCallSchedule, "uid": uid,
		"name":        payloadcore.FirstNonBlank(derefIncident(v.Name), scheduleID),
		"provider":    payloadcore.FirstNonBlank(v.Provider, "pagerduty"),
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
			"source_uid":        pagerdutyNodeUID(topologyLabelEscalationPolicy, policyID),
			"target_key":        uid,
			"resolution_method": "exact_schedule_escalation_policy_id",
		})
	}
	return nil
}

// extractServiceDependency handles one observed service-dependency fact.
func extractServiceDependency(env facts.Envelope, edges *[]map[string]any, tally *pagerdutyTopologyTally) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyServiceDependency(env)
	if err != nil {
		return err
	}
	dependent := strings.TrimSpace(v.DependentServiceID)
	supporting := strings.TrimSpace(v.SupportingServiceID)
	if dependent == "" || supporting == "" {
		tally.skipped++
		return nil
	}
	*edges = append(*edges, map[string]any{
		"relationship_type": "DEPENDS_ON_SERVICE",
		"source_label":      topologyLabelPagerDutyService,
		"target_label":      topologyLabelPagerDutyService,
		"source_uid":        pagerdutyNodeUID(topologyLabelPagerDutyService, dependent),
		"target_key":        pagerdutyNodeUID(topologyLabelPagerDutyService, supporting),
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
	v, err := schemadecode.DecodeIncidentRecord(env)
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
		serviceID = payloadcore.FirstNonBlank(serviceID, derefIncident(v.Service.ID))
	}
	uid := pagerdutyNodeUID(topologyLabelIncident, incidentID)
	severity := derefIncident(v.Urgency)
	if v.Priority != nil && derefIncident(v.Priority.Summary) != "" {
		severity = derefIncident(v.Priority.Summary)
	}
	if !addNode(map[string]any{
		"label": topologyLabelIncident, "uid": uid,
		"name":        payloadcore.FirstNonBlank(derefIncident(v.Title), incidentID),
		"title":       derefIncident(v.Title),
		"provider":    payloadcore.FirstNonBlank(v.Provider, "pagerduty"),
		"provider_id": incidentID, "provider_uid": incidentID,
		"status":         derefIncident(v.Status),
		"severity":       severity,
		"urgency":        derefIncident(v.Urgency),
		"service_id":     serviceID,
		"sanitized_url":  payloadcore.FirstNonBlank(derefIncident(v.SanitizedHTMLURL), derefIncident(v.SourceURL)),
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
			"target_key":        pagerdutyNodeUID(topologyLabelPagerDutyService, serviceID),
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

// extractRepositoryBridges appends OWNED_BY_REPO and SUPPORTS_WORKLOAD for
// each input whose routing evidence reaches exact convergence. The
// repository key is the declared evidence's exact repo_id, admitted only
// through the same graph-eligibility gate as the routing evidence writer.
func extractRepositoryBridges(inputs []IncidentRoutingEvidenceInput, edges *[]map[string]any) {
	for _, input := range inputs {
		rows, _ := ExtractIncidentRoutingEvidenceRows(input)
		serviceID := strings.TrimSpace(input.Incident.ServiceID)
		if serviceID == "" {
			continue
		}
		for _, row := range rows {
			if payloadcore.AnyToString(row["slot"]) != incidentRoutingSlotIntended {
				continue
			}
			repoID := strings.TrimSpace(payloadcore.AnyToString(row["repo_id"]))
			if repoID == "" {
				continue
			}
			sourceUID := pagerdutyNodeUID(topologyLabelPagerDutyService, serviceID)
			*edges = append(*edges, map[string]any{
				"relationship_type": "OWNED_BY_REPO",
				"source_label":      topologyLabelPagerDutyService,
				"target_label":      "Repository",
				"source_uid":        sourceUID,
				"target_key":        repoID,
				"resolution_method": "exact_declared_applied_observed_convergence",
			})
			if name := strings.TrimSpace(input.Incident.ServiceName); name != "" {
				*edges = append(*edges, map[string]any{
					"relationship_type": "SUPPORTS_WORKLOAD",
					"source_label":      topologyLabelPagerDutyService,
					"target_label":      "Workload",
					"source_uid":        sourceUID,
					"target_key":        name,
					"repo_id":           repoID,
					"resolution_method": "exact_workload_name_in_owning_repository",
				})
			}
		}
	}
}

// derefIncident returns the pointed-to string or "" when nil.
func derefIncident(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
