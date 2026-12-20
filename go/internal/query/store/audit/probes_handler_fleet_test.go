// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// incidentFleetHandlerProbes drives the incident and PagerDuty fleet family
// (incident.list, incident.pagerduty.services.list,
// incident.pagerduty.escalation_policies.list, incident.pagerduty.oncall.read)
// through the production-wired IncidentHandler, whose Fleet sub-handler serves
// the four GET /api/v0/incidents* routes (#11212).
func incidentFleetHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredIncidentHandler(sql, graph), target, "")
		}}
	}
	return []handlerProbe{
		get("incident.list", "browse", "/api/v0/incidents?limit=10"),
		get("incident.list", "filtered",
			"/api/v0/incidents?provider=pagerduty&status=triggered&severity=critical&urgency=high"+
				"&service_id=PSVC1&service_name=checkout&escalation_policy_id=PESC1&team_id=PTEAM1"+
				"&scope_id=scope:a&q=checkout&since=2026-01-01T00:00:00Z&until=2026-01-02T00:00:00Z&limit=10"),
		get("incident.pagerduty.services.list", "browse", "/api/v0/incidents/services?limit=10"),
		get("incident.pagerduty.services.list", "filtered",
			"/api/v0/incidents/services?service_id=PSVC1&escalation_policy_id=PESC1&team_id=PTEAM1"+
				"&service_type=technical&scope_id=scope:a&q=checkout&limit=10"),
		get("incident.pagerduty.escalation_policies.list", "browse",
			"/api/v0/incidents/escalation-policies?limit=10"),
		get("incident.pagerduty.escalation_policies.list", "by service and team",
			"/api/v0/incidents/escalation-policies?service_id=PSVC1&team_id=PTEAM1&scope_id=scope:a&q=checkout&limit=10"),
		get("incident.pagerduty.oncall.read", "browse", "/api/v0/incidents/oncall?limit=10"),
		get("incident.pagerduty.oncall.read", "by schedule and service",
			"/api/v0/incidents/oncall?schedule_id=PSCH1&service_id=PSVC1&escalation_policy_id=PESC1&team_id=PTEAM1&scope_id=scope:a&q=checkout&limit=10"),
	}
}

// TestIncidentFleetHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN
// pair for the incident fleet family (#11212). RED: each capability fails a
// planted declaration missing the read table its route reads. GREEN: the
// matrix declarations pass the family probes as measured.
func TestIncidentFleetHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := incidentFleetHandlerProbes()
	measured := measureProbes(probes)
	drops := []struct{ capability, store string }{
		{"incident.list", audit.ReadTablePrefix + "incidents_current"},
		{"incident.pagerduty.services.list", audit.ReadTablePrefix + "pagerduty_entities_current"},
		{"incident.pagerduty.escalation_policies.list", audit.ReadTablePrefix + "pagerduty_entities_current"},
		{"incident.pagerduty.oncall.read", audit.ReadTablePrefix + "pagerduty_entities_current"},
	}
	for _, d := range drops {
		planted := map[string][]string{}
		for capability, stores := range declared {
			planted[capability] = stores
		}
		planted[d.capability] = withoutStore(declared[d.capability], d.store)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), d.capability), func(p string) bool {
			return strings.Contains(p, d.store)
		}) {
			t.Errorf("RED: %s without %s passes its probes", d.capability, d.store)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, d := range drops {
		for _, problem := range problemsNaming(green, d.capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
