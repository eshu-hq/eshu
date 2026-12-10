// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// FleetEnrichmentStatus reports why a FleetEnrichmentSection holds its items.
type FleetEnrichmentStatus string

// Fleet enrichment section statuses, mirroring kubernetes.LiveSectionStatus.
const (
	FleetSectionAttached    FleetEnrichmentStatus = "attached"
	FleetSectionNoBinding   FleetEnrichmentStatus = "no_binding"
	FleetSectionNotGranted  FleetEnrichmentStatus = "not_granted"
	FleetSectionUnavailable FleetEnrichmentStatus = "unavailable"
	FleetSectionReadFailed  FleetEnrichmentStatus = "read_failed"
)

// FleetEnrichmentSource names the read models FleetEnrichmentSection reads.
const FleetEnrichmentSource = "pagerduty_entities_current,incidents_current"

// FleetEnrichmentSection is the bounded PagerDuty and incident block attached
// to repository, workload, graph-target, and single-incident context answers.
// Slices are never nil.
type FleetEnrichmentSection struct {
	Status             FleetEnrichmentStatus      `json:"status"`
	Source             string                     `json:"source"`
	Services           []FleetPagerDutyServiceRow `json:"services"`
	EscalationPolicies []FleetEscalationPolicyRow `json:"escalation_policies"`
	CurrentOnCalls     []FleetOnCallScheduleRow   `json:"current_on_calls"`
	RecentIncidents    []FleetIncidentRow         `json:"recent_incidents"`
	Count              int                        `json:"count"`
	Limit              int                        `json:"limit"`
	Truncated          bool                       `json:"truncated"`
	BindingTruncated   bool                       `json:"binding_truncated"`
}

// Map returns the section as a JSON-ready map for map-shaped payloads.
func (s FleetEnrichmentSection) Map() map[string]any {
	return map[string]any{
		"status":              string(s.Status),
		"source":              s.Source,
		"services":            s.Services,
		"escalation_policies": s.EscalationPolicies,
		"current_on_calls":    s.CurrentOnCalls,
		"recent_incidents":    s.RecentIncidents,
		"count":               s.Count,
		"limit":               s.Limit,
		"truncated":           s.Truncated,
		"binding_truncated":   s.BindingTruncated,
	}
}

func newFleetEnrichmentSection(status FleetEnrichmentStatus) FleetEnrichmentSection {
	return FleetEnrichmentSection{
		Status:             status,
		Source:             FleetEnrichmentSource,
		Services:           []FleetPagerDutyServiceRow{},
		EscalationPolicies: []FleetEscalationPolicyRow{},
		CurrentOnCalls:     []FleetOnCallScheduleRow{},
		RecentIncidents:    []FleetIncidentRow{},
		Limit:              FleetEnrichmentMaxItems,
	}
}

// FleetEnricher attaches bounded PagerDuty services, escalation policies,
// redacted current on-call schedules, and recent incidents to repository,
// workload, graph-target, and incident answers using #12236 Neo4j edges and
// #12235 Postgres read models. The zero value reports FleetSectionUnavailable.
type FleetEnricher struct {
	Store FleetStore
	Graph querycontract.GraphQuery
}

// NewFleetEnricher builds a FleetEnricher over the Postgres fleet read store
// and the canonical Neo4j graph reader.
func NewFleetEnricher(store FleetStore, graph querycontract.GraphQuery) FleetEnricher {
	return FleetEnricher{Store: store, Graph: graph}
}

// NewFleetEnricherWithReadStore builds a FleetEnricher over a guarded
// query-only Postgres reader and the canonical Neo4j graph reader. A nil
// reader leaves Store nil so callers receive FleetSectionUnavailable instead
// of read_failed.
func NewFleetEnricherWithReadStore(reader db.Queryer, graph querycontract.GraphQuery) FleetEnricher {
	var store FleetStore
	if reader != nil {
		store = NewPostgresFleetStoreWithReadStore(reader)
	}
	return FleetEnricher{Store: store, Graph: graph}
}

// ForRepository enriches a repository answer through PagerDutyService-[:OWNED_BY_REPO]->Repository.
// Fails closed when grant excludes repoID.
func (e FleetEnricher) ForRepository(ctx context.Context, repoID string, grant FleetGrant) (FleetEnrichmentSection, error) {
	if e.Store == nil || e.Graph == nil {
		return newFleetEnrichmentSection(FleetSectionUnavailable), nil
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	if grant.empty() || !grant.allowsID(repoID) {
		return newFleetEnrichmentSection(FleetSectionNotGranted), nil
	}
	binding, err := e.bindServices(ctx, fleetBindRepoServicesCypher, map[string]any{"repo_id": repoID}, grant, "bind pagerduty services for repository")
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

// ForWorkload enriches a workload answer through PagerDutyService-[:SUPPORTS_WORKLOAD]->Workload.
func (e FleetEnricher) ForWorkload(ctx context.Context, workloadID string, grant FleetGrant) (FleetEnrichmentSection, error) {
	if e.Store == nil || e.Graph == nil {
		return newFleetEnrichmentSection(FleetSectionUnavailable), nil
	}
	workloadID = strings.TrimSpace(workloadID)
	if workloadID == "" {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	if grant.empty() {
		return newFleetEnrichmentSection(FleetSectionNotGranted), nil
	}
	binding, err := e.bindServices(ctx, fleetBindWorkloadServicesCypher, map[string]any{"workload_id": workloadID}, grant, "bind pagerduty services for workload")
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

// ForGraphTarget enriches any resolved graph target node (Repository, Workload,
// PagerDutyService, EscalationPolicy, OnCallSchedule, Incident, AlertRule) or
// falls back to repoID when the target label has no direct PagerDuty bridge.
func (e FleetEnricher) ForGraphTarget(ctx context.Context, targetLabel, targetUID, repoID string, grant FleetGrant) (FleetEnrichmentSection, error) {
	if e.Store == nil || e.Graph == nil {
		return newFleetEnrichmentSection(FleetSectionUnavailable), nil
	}
	if grant.empty() {
		return newFleetEnrichmentSection(FleetSectionNotGranted), nil
	}
	targetLabel = strings.TrimSpace(targetLabel)
	targetUID = strings.TrimSpace(targetUID)
	repoID = strings.TrimSpace(repoID)

	switch targetLabel {
	case "Repository":
		id := repoID
		if id == "" {
			id = targetUID
		}
		return e.ForRepository(ctx, id, grant)
	case "Workload":
		return e.ForWorkload(ctx, targetUID, grant)
	case "PagerDutyService":
		if targetUID == "" {
			return newFleetEnrichmentSection(FleetSectionNoBinding), nil
		}
		return e.enrichFromTargetServices(ctx, fleetBindServiceByUIDCypher, targetUID, grant, "bind pagerduty service target")
	case "Incident":
		if targetUID == "" {
			return newFleetEnrichmentSection(FleetSectionNoBinding), nil
		}
		return e.enrichFromTargetServices(ctx, fleetBindIncidentServicesCypher, targetUID, grant, "bind incident pagerduty service")
	case "AlertRule":
		if targetUID == "" {
			return newFleetEnrichmentSection(FleetSectionNoBinding), nil
		}
		return e.enrichFromTargetServices(ctx, fleetBindAlertRuleServicesCypher, targetUID, grant, "bind alert rule pagerduty service")
	case "EscalationPolicy":
		if targetUID == "" {
			return newFleetEnrichmentSection(FleetSectionNoBinding), nil
		}
		return e.enrichFromPolicyOrSchedule(ctx, fleetBindEscalationPolicyByUIDCypher, targetUID, grant, "bind escalation policy target")
	case "OnCallSchedule":
		if targetUID == "" {
			return newFleetEnrichmentSection(FleetSectionNoBinding), nil
		}
		return e.enrichFromPolicyOrSchedule(ctx, fleetBindScheduleByUIDCypher, targetUID, grant, "bind on-call schedule target")
	default:
		if repoID != "" {
			return e.ForRepository(ctx, repoID, grant)
		}
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
}

// ForIncident enriches an incident context packet directly from the incident's
// service_id and/or escalation_policy_id. Works with Postgres alone even when
// Graph is nil, and optionally expands graph routing edges when Graph is wired.
func (e FleetEnricher) ForIncident(ctx context.Context, serviceID, escalationPolicyID string, grant FleetGrant) (FleetEnrichmentSection, error) {
	if e.Store == nil {
		return newFleetEnrichmentSection(FleetSectionUnavailable), nil
	}
	serviceID = strings.TrimSpace(serviceID)
	escalationPolicyID = strings.TrimSpace(escalationPolicyID)
	if serviceID == "" && escalationPolicyID == "" {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	if grant.empty() {
		return newFleetEnrichmentSection(FleetSectionNotGranted), nil
	}
	binding := fleetGraphBinding{}
	if serviceID != "" {
		binding.ServiceIDs = []string{serviceID}
		binding.ServiceUIDs = []string{fleetPagerDutyNodeUID("PagerDutyService", serviceID)}
	}
	if escalationPolicyID != "" {
		binding.EscalationPolicyIDs = []string{escalationPolicyID}
		binding.PolicyUIDs = []string{fleetPagerDutyNodeUID("EscalationPolicy", escalationPolicyID)}
	}
	if e.Graph != nil {
		if err := e.expandRouting(ctx, &binding, grant); err != nil {
			section := newFleetEnrichmentSection(FleetSectionReadFailed)
			section.BindingTruncated = binding.Truncated
			return section, err
		}
	}
	return e.hydrateBound(ctx, binding, grant)
}

func (e FleetEnricher) hydrateBound(ctx context.Context, binding fleetGraphBinding, grant FleetGrant) (FleetEnrichmentSection, error) {
	if binding.empty() {
		return newFleetEnrichmentSection(FleetSectionNoBinding), nil
	}
	section := newFleetEnrichmentSection(FleetSectionAttached)
	section.BindingTruncated = binding.Truncated

	policyIDs := append([]string{}, binding.EscalationPolicyIDs...)
	if len(binding.ServiceIDs) > 0 {
		svcRows, err := e.Store.ListPagerDutyEntities(ctx, FleetEntityFilter{
			Match: FleetEntityMatch{
				EntityKinds: []string{FleetEntityKindService, FleetEntityKindBusinessService},
				EntityIDs:   binding.ServiceIDs,
			},
			Grant: grant,
			Limit: FleetEnrichmentMaxItems + 1,
		})
		if err != nil {
			failed := newFleetEnrichmentSection(FleetSectionReadFailed)
			failed.BindingTruncated = binding.Truncated
			return failed, fmt.Errorf("lookup bound pagerduty services: %w", err)
		}
		if len(svcRows) > FleetEnrichmentMaxItems {
			section.Truncated = true
			svcRows = svcRows[:FleetEnrichmentMaxItems]
		}
		for _, row := range svcRows {
			section.Services = append(section.Services, projectPagerDutyServiceRow(row))
			if row.EscalationPolicyID != "" {
				policyIDs = append(policyIDs, row.EscalationPolicyID)
			}
		}
	}
	policyIDs = cleanFleetIDs(policyIDs)

	if len(policyIDs) > 0 {
		epRows, err := e.Store.ListPagerDutyEntities(ctx, FleetEntityFilter{
			Match: FleetEntityMatch{
				EntityKinds: []string{FleetEntityKindEscalationPolicy},
				EntityIDs:   policyIDs,
			},
			Grant: grant,
			Limit: FleetEnrichmentMaxItems + 1,
		})
		if err != nil {
			failed := newFleetEnrichmentSection(FleetSectionReadFailed)
			failed.BindingTruncated = binding.Truncated
			return failed, fmt.Errorf("lookup bound escalation policies: %w", err)
		}
		if len(epRows) > FleetEnrichmentMaxItems {
			section.Truncated = true
			epRows = epRows[:FleetEnrichmentMaxItems]
		}
		for _, row := range epRows {
			section.EscalationPolicies = append(section.EscalationPolicies, projectEscalationPolicyRow(row))
		}
	}

	if len(binding.ScheduleIDs) > 0 || len(policyIDs) > 0 {
		schedules, truncated, err := e.lookupBoundSchedules(ctx, binding.ScheduleIDs, policyIDs, grant)
		if err != nil {
			failed := newFleetEnrichmentSection(FleetSectionReadFailed)
			failed.BindingTruncated = binding.Truncated
			return failed, fmt.Errorf("lookup bound on-call schedules: %w", err)
		}
		if truncated {
			section.Truncated = true
		}
		section.CurrentOnCalls = schedules
	}

	if len(binding.ServiceIDs) > 0 || len(policyIDs) > 0 {
		incMatch := FleetIncidentMatch{}
		if len(binding.ServiceIDs) > 0 {
			incMatch.ServiceIDs = binding.ServiceIDs
		} else {
			incMatch.EscalationPolicyIDs = policyIDs
		}
		incRows, err := e.Store.ListIncidents(ctx, FleetIncidentFilter{
			Match: incMatch,
			Grant: grant,
			Limit: FleetEnrichmentMaxItems + 1,
		})
		if err != nil {
			failed := newFleetEnrichmentSection(FleetSectionReadFailed)
			failed.BindingTruncated = binding.Truncated
			return failed, fmt.Errorf("lookup bound recent incidents: %w", err)
		}
		if len(incRows) > FleetEnrichmentMaxItems {
			section.Truncated = true
			incRows = incRows[:FleetEnrichmentMaxItems]
		}
		if incRows != nil {
			section.RecentIncidents = incRows
		}
	}

	section.Count = len(section.Services) + len(section.EscalationPolicies) + len(section.CurrentOnCalls) + len(section.RecentIncidents)
	return section, nil
}

func (e FleetEnricher) lookupBoundSchedules(
	ctx context.Context,
	scheduleIDs []string,
	policyIDs []string,
	grant FleetGrant,
) ([]FleetOnCallScheduleRow, bool, error) {
	seen := make(map[string]struct{})
	out := make([]FleetOnCallScheduleRow, 0)
	truncated := false

	appendRows := func(rows []FleetEntityRow) {
		if len(rows) > FleetEnrichmentMaxItems {
			truncated = true
			rows = rows[:FleetEnrichmentMaxItems]
		}
		for _, row := range rows {
			key := row.ScopeID + "\x1f" + row.EntityID
			if _, dup := seen[key]; dup {
				continue
			}
			if len(out) >= FleetEnrichmentMaxItems {
				truncated = true
				return
			}
			seen[key] = struct{}{}
			out = append(out, projectOnCallScheduleRow(row))
		}
	}

	if len(scheduleIDs) > 0 {
		rows, err := e.Store.ListPagerDutyEntities(ctx, FleetEntityFilter{
			Match: FleetEntityMatch{
				EntityKinds: []string{FleetEntityKindSchedule},
				EntityIDs:   scheduleIDs,
			},
			Grant: grant,
			Limit: FleetEnrichmentMaxItems + 1,
		})
		if err != nil {
			return nil, false, err
		}
		appendRows(rows)
	}
	if len(policyIDs) > 0 && len(out) < FleetEnrichmentMaxItems {
		rows, err := e.Store.ListPagerDutyEntities(ctx, FleetEntityFilter{
			Match: FleetEntityMatch{
				EntityKinds:         []string{FleetEntityKindSchedule},
				EscalationPolicyIDs: policyIDs,
			},
			Grant: grant,
			Limit: FleetEnrichmentMaxItems + 1,
		})
		if err != nil {
			return nil, false, err
		}
		appendRows(rows)
	}
	return out, truncated, nil
}
