// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// TestPagerDutyAndIncidentsReadQueryPlansLive seeds pagerduty_entities_current
// and incidents_current through the production writer and proves via
// EXPLAIN (ANALYZE, BUFFERS) that the shipped fleet query builders use indexes
// instead of falling back to a Seq Scan.
func TestPagerDutyAndIncidentsReadQueryPlansLive(t *testing.T) {
	ctx, db := openPagerDutyEntitiesProofDB(t)
	store := pgpd.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	kinds := []string{"service", "business_service", "escalation_policy", "schedule"}
	statuses := []string{"triggered", "acknowledged", "resolved"}
	for s := range 10 {
		scopeID := fmt.Sprintf("pagerduty:plan-scope:%02d", s)
		genID := fmt.Sprintf("gen-pd-plan-%02d", s)
		seedPagerDutyScope(ctx, t, db, scopeID, genID, genID, now)

		entities := make([]pgpd.Entity, 0, 800)
		incidents := make([]pgpd.Incident, 0, 800)
		for i := range 800 {
			kind := kinds[i%len(kinds)]
			svcID := fmt.Sprintf("PSVC%04d", i%150)
			epID := fmt.Sprintf("PEP%04d", i%80)
			entities = append(entities, pgpd.Entity{
				EntityKind:           kind,
				EntityID:             fmt.Sprintf("P%02d%04d", s, i),
				FencingToken:         10,
				Provider:             "pagerduty",
				Name:                 fmt.Sprintf("Checkout %s %04d", kind, i),
				ServiceID:            svcID,
				EscalationPolicyID:   epID,
				EscalationPolicyName: fmt.Sprintf("Policy %s", epID),
				TeamIDs:              []string{fmt.Sprintf("PTEAM%02d", i%30)},
				ObservedAt:           now,
			})
			created := now.Add(-time.Duration(i) * time.Minute)
			var createdPtr *time.Time
			if i%40 != 39 {
				createdPtr = &created
			}
			incidents = append(incidents, pgpd.Incident{
				Provider:             "pagerduty",
				IncidentID:           fmt.Sprintf("PINC%02d%04d", s, i),
				FencingToken:         10,
				IncidentNumber:       fmt.Sprintf("%d", s*1000+i),
				Title:                fmt.Sprintf("Checkout latency spike %04d", i),
				Status:               statuses[i%len(statuses)],
				Severity:             "critical",
				Urgency:              "high",
				ServiceID:            svcID,
				ServiceName:          fmt.Sprintf("svc-%04d", i%150),
				EscalationPolicyID:   epID,
				EscalationPolicyName: fmt.Sprintf("Policy %s", epID),
				TeamIDs:              []string{fmt.Sprintf("PTEAM%02d", i%30)},
				CreatedAt:            createdPtr,
				IncidentUpdatedAt:    createdPtr,
				ObservedAt:           now,
			})
		}
		if _, err := store.ReplaceScopeGeneration(ctx, pgpd.GenerationWrite{
			ScopeID:         scopeID,
			GenerationID:    genID,
			Entities:        entities,
			Incidents:       incidents,
			Complete:        true,
			FencingToken:    10,
			HasFencingToken: true,
		}); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
	}
	mustExecPDSQL(ctx, t, db, "analyze entities", `ANALYZE pagerduty_entities_current`)
	mustExecPDSQL(ctx, t, db, "analyze incidents", `ANALYZE incidents_current`)

	allGrant := incident.FleetGrant{AllScopes: true}

	entityCases := []struct {
		name    string
		filter  incident.FleetEntityFilter
		indexes []string
	}{
		{
			name: "pagerduty_services_fleet_browse",
			filter: incident.FleetEntityFilter{
				Match: incident.FleetEntityMatch{EntityKinds: []string{"service", "business_service"}},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"pagerduty_entities_current_fleet_browse_idx"},
		},
		{
			name: "pagerduty_escalation_policies_browse",
			filter: incident.FleetEntityFilter{
				Match: incident.FleetEntityMatch{EntityKinds: []string{"escalation_policy"}},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"pagerduty_entities_current_fleet_browse_idx"},
		},
		{
			name: "pagerduty_oncall_schedules_browse",
			filter: incident.FleetEntityFilter{
				Match: incident.FleetEntityMatch{EntityKinds: []string{"schedule"}},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"pagerduty_entities_current_fleet_browse_idx"},
		},
		{
			name: "pagerduty_services_by_team",
			filter: incident.FleetEntityFilter{
				Match: incident.FleetEntityMatch{
					EntityKinds: []string{"service", "business_service"},
					TeamID:      "PTEAM07",
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"pagerduty_entities_current_team_ids_gin_idx", "pagerduty_entities_current_fleet_browse_idx"},
		},
	}
	for _, tc := range entityCases {
		query, args, err := incident.BuildListPagerDutyEntitiesQuery(tc.filter)
		if err != nil {
			t.Fatalf("%s build query: %v", tc.name, err)
		}
		plan := explainPDJSON(ctx, t, db, tc.name, query, args...)
		assertPDUsesIndex(t, tc.name, plan, tc.indexes...)
		assertPDNoSeqScan(t, tc.name, "pagerduty_entities_current", plan)
	}

	deepCursorTS := now.Add(-400 * time.Minute)
	incidentCases := []struct {
		name     string
		filter   incident.FleetIncidentFilter
		indexes  []string
		forbidOp string
	}{
		{
			name: "incidents_by_provider_status",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{Provider: "pagerduty", Status: "triggered"},
				Grant: allGrant,
				Limit: 51,
			},
			indexes:  []string{"incidents_current_provider_status_created_idx"},
			forbidOp: "Sort",
		},
		{
			name: "incidents_by_service_id",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{ServiceID: "PSVC0012", Status: "triggered"},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"incidents_current_service_id_idx"},
		},
		{
			name: "incidents_by_scope",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{ScopeID: "pagerduty:plan-scope:01"},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"incidents_current_scope_browse_idx"},
		},
		{
			name: "incidents_fleet_unfiltered",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{},
				Grant: allGrant,
				Limit: 51,
			},
			indexes:  []string{"incidents_current_fleet_created_browse_idx"},
			forbidOp: "Sort",
		},
		{
			// Outer UNION ALL merge sort is bounded to <= 2*LIMIT rows because
			// each arm stops at LIMIT on incidents_current_fleet_created_browse_idx.
			name: "incidents_cursor_deep_non_null",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{},
				Grant: allGrant,
				After: &incident.FleetIncidentKeyset{
					CreatedAt:  &deepCursorTS,
					IncidentID: "PINC050400",
					Provider:   "pagerduty",
					ScopeID:    "pagerduty:plan-scope:05",
				},
				Limit: 51,
			},
			indexes: []string{"incidents_current_fleet_created_browse_idx"},
		},
		{
			name: "incidents_cursor_null_tail",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{},
				Grant: allGrant,
				After: &incident.FleetIncidentKeyset{
					IncidentID: "PINC030039",
					Provider:   "pagerduty",
					ScopeID:    "pagerduty:plan-scope:03",
				},
				Limit: 51,
			},
			indexes: []string{"incidents_current_fleet_created_browse_idx"},
		},
		{
			name: "incidents_scoped_grant",
			filter: incident.FleetIncidentFilter{
				Match: incident.FleetIncidentMatch{},
				Grant: incident.FleetGrant{
					AllowedScopeIDs: []string{"pagerduty:plan-scope:02", "pagerduty:plan-scope:04"},
				},
				Limit: 51,
			},
			indexes: []string{"incidents_current_scope_browse_idx", "incidents_current_fleet_created_browse_idx"},
		},
	}
	for _, tc := range incidentCases {
		query, args, err := incident.BuildListIncidentsQuery(tc.filter)
		if err != nil {
			t.Fatalf("%s build query: %v", tc.name, err)
		}
		plan := explainPDJSON(ctx, t, db, tc.name, query, args...)
		assertPDUsesIndex(t, tc.name, plan, tc.indexes...)
		assertPDNoSeqScan(t, tc.name, "incidents_current", plan)
		if tc.forbidOp != "" && planHasNodeType(plan, tc.forbidOp) {
			t.Fatalf("%s unexpectedly planned %s node", tc.name, tc.forbidOp)
		}
	}
}

func planHasNodeType(node map[string]any, want string) bool {
	if nt, _ := node["Node Type"].(string); nt == want {
		return true
	}
	if sub, ok := node["Plan"].(map[string]any); ok && planHasNodeType(sub, want) {
		return true
	}
	if children, ok := node["Plans"].([]any); ok {
		for _, raw := range children {
			if child, ok := raw.(map[string]any); ok && planHasNodeType(child, want) {
				return true
			}
		}
	}
	return false
}
