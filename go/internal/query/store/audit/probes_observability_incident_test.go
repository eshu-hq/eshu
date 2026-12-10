// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// observabilityAssetsAndIncidentFleetProbes exercises the Postgres read-model
// stores behind the seven #12237 fleet endpoints (observability_assets_current,
// incidents_current, pagerduty_entities_current) under all-scopes and scoped
// grants plus keyed lookups so the store audit proves every declared read
// table and capability.
func observabilityAssetsAndIncidentFleetProbes() []probe {
	allObs := obsassets.AssetGrant{AllScopes: true}
	scopedObs := obsassets.AssetGrant{AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"}}
	obsStore := func(recorder *audit.Recorder) obsassets.PostgresAssetStore {
		return obsassets.NewPostgresAssetStoreWithReadStore(recorder)
	}
	listObs := func(filter obsassets.AssetFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = obsStore(recorder).ListAssets(ctx, filter)
		}
	}
	lookupObs := func(lookup obsassets.AssetLookup) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = obsStore(recorder).LookupAssets(ctx, lookup)
		}
	}

	allInc := incident.FleetGrant{AllScopes: true}
	scopedInc := incident.FleetGrant{AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"}}
	incStore := func(recorder *audit.Recorder) incident.PostgresFleetStore {
		return incident.NewPostgresFleetStoreWithReadStore(recorder)
	}
	listInc := func(filter incident.FleetIncidentFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = incStore(recorder).ListIncidents(ctx, filter)
		}
	}
	listPD := func(filter incident.FleetEntityFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = incStore(recorder).ListPagerDutyEntities(ctx, filter)
		}
	}

	return []probe{
		{obsassets.CapabilityDashboards, "browse, all scopes", listObs(obsassets.AssetFilter{
			Match: obsassets.AssetMatch{AssetKinds: obsassets.DashboardAssetKinds}, Grant: allObs, Limit: 10,
		})},
		{obsassets.CapabilityDashboards, "graph bound keys, scoped grant", listObs(obsassets.AssetFilter{
			Match: obsassets.AssetMatch{
				AssetKinds: obsassets.DashboardAssetKinds, WorkloadID: "w", HasBoundKeys: true,
				BoundKeys: []obsassets.AssetKey{{ScopeID: "scope:a", AssetID: "dashboard:g:d1"}},
			}, Grant: scopedObs, Limit: 10,
		})},
		{obsassets.CapabilityDashboards, "keyed lookup, scoped grant", lookupObs(obsassets.AssetLookup{
			Keys: []obsassets.AssetKey{{ScopeID: "scope:a", AssetID: "dashboard:g:d1"}}, Grant: scopedObs, Limit: 10,
		})},
		{obsassets.CapabilityRules, "state and severity, all scopes", listObs(obsassets.AssetFilter{
			Match: obsassets.AssetMatch{AssetKinds: obsassets.RuleAssetKinds, State: "firing", Severity: "critical"}, Grant: allObs, Limit: 10,
		})},
		{obsassets.CapabilitySignals, "service and namespace, scoped grant", listObs(obsassets.AssetFilter{
			Match: obsassets.AssetMatch{AssetKinds: obsassets.SignalAssetKinds, ServiceName: "checkout", Namespace: "prod"}, Grant: scopedObs, Limit: 10,
		})},
		{incident.CapabilityListIncidents, "browse, all scopes", listInc(incident.FleetIncidentFilter{
			Match: incident.FleetIncidentMatch{Provider: "pagerduty", Status: "triggered"}, Grant: allInc, Limit: 10,
		})},
		{incident.CapabilityListIncidents, "service and team, scoped grant", listInc(incident.FleetIncidentFilter{
			Match: incident.FleetIncidentMatch{ServiceID: "PSVC1", TeamID: "PTEAM1"}, Grant: scopedInc, Limit: 10,
		})},
		{incident.CapabilityListPagerDutyServices, "services browse, scoped grant", listPD(incident.FleetEntityFilter{
			Match: incident.FleetEntityMatch{EntityKinds: []string{"service", "business_service"}}, Grant: scopedInc, Limit: 10,
		})},
		{incident.CapabilityListEscalationPolicies, "escalation policies by service, all scopes", listPD(incident.FleetEntityFilter{
			Match: incident.FleetEntityMatch{EntityKinds: []string{"escalation_policy"}, ServiceID: "PSVC1"}, Grant: allInc, Limit: 10,
		})},
		{incident.CapabilityGetOnCallSchedule, "schedules by service, scoped grant", listPD(incident.FleetEntityFilter{
			Match: incident.FleetEntityMatch{EntityKinds: []string{"schedule"}, ServiceID: "PSVC1"}, Grant: scopedInc, Limit: 10,
		})},
	}
}
