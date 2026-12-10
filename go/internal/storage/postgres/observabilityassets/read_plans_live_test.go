// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets_test

import (
	"fmt"
	"testing"
	"time"

	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

// TestObservabilityAssetsReadQueryPlansLive seeds 10,000 rows through the
// production writer and proves via EXPLAIN (ANALYZE, BUFFERS) that the exact
// shipped SQL from BuildListAssetsQuery and BuildLookupAssetsQuery uses the
// indexes on observability_assets_current without falling back to a Seq Scan.
func TestObservabilityAssetsReadQueryPlansLive(t *testing.T) {
	ctx, db := openObservabilityAssetsProofDB(t)
	store := pgobs.NewStore(postgres.SQLDB{DB: db})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	kinds := []string{"dashboard", "alert_rule", "recording_rule", "active_alert", "log_stream", "traced_service", "service_graph_edge", "scrape_target"}
	providers := []string{"grafana", "mimir", "loki", "tempo"}
	for s := range 10 {
		scopeID := fmt.Sprintf("obs:plan-scope:%02d", s)
		genID := fmt.Sprintf("gen-plan-%02d", s)
		seedObservabilityScope(ctx, t, db, scopeID, genID, genID, now)
		batch := make([]pgobs.Asset, 0, 1000)
		for i := range 1000 {
			kind := kinds[i%len(kinds)]
			provider := providers[i%len(providers)]
			state := ""
			severity := ""
			if kind == "alert_rule" || kind == "active_alert" {
				if i%17 == 0 {
					state = "firing"
					severity = "critical"
				} else {
					state = "normal"
					severity = "warning"
				}
			}
			batch = append(batch, pgobs.Asset{
				AssetID:           fmt.Sprintf("%s:inst-%02d:uid-%04d", kind, s, i),
				FencingToken:      10,
				AssetKind:         kind,
				Provider:          provider,
				SourceClass:       "observed",
				SourceInstanceID:  fmt.Sprintf("inst-%02d", s),
				ProviderObjectUID: fmt.Sprintf("uid-%04d", i),
				Title:             fmt.Sprintf("Checkout %s %04d", kind, i),
				Name:              fmt.Sprintf("checkout-%s-%04d", kind, i),
				ServiceName:       fmt.Sprintf("svc-%04d", i%200),
				Namespace:         fmt.Sprintf("ns-%02d", i%40),
				ClusterName:       "cluster-qa",
				State:             state,
				Severity:          severity,
				ObservedAt:        now,
			})
		}
		if _, err := store.ReplaceScopeGeneration(ctx, pgobs.GenerationWrite{
			ScopeID:         scopeID,
			GenerationID:    genID,
			Assets:          batch,
			Complete:        true,
			FencingToken:    10,
			HasFencingToken: true,
		}); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
	}
	mustExecObsSQL(ctx, t, db, "analyze", `ANALYZE observability_assets_current`)

	allGrant := obsassets.AssetGrant{AllScopes: true}
	cases := []struct {
		name    string
		filter  obsassets.AssetFilter
		indexes []string
	}{
		{
			name: "dashboards_fleet_browse",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{AssetKinds: []string{"dashboard"}},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_fleet_browse_idx"},
		},
		{
			name: "rules_firing_critical",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{
					AssetKinds: []string{"alert_rule", "recording_rule", "active_alert"},
					State:      "firing",
					Severity:   "critical",
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_state_severity_idx", "observability_assets_current_fleet_browse_idx"},
		},
		{
			name: "signals_by_service_name",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{
					AssetKinds:  []string{"log_stream", "traced_service", "service_graph_edge", "scrape_target"},
					ServiceName: "svc-0007",
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_service_name_idx"},
		},
		{
			name: "dashboards_by_namespace",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{
					AssetKinds: []string{"dashboard"},
					Namespace:  "ns-03",
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_namespace_idx", "observability_assets_current_fleet_browse_idx"},
		},
		{
			name: "dashboards_title_trgm",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{
					AssetKinds: []string{"dashboard"},
					Query:      "Checkout dashboard 0040",
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_title_trgm_idx", "observability_assets_current_name_trgm_idx", "observability_assets_current_fleet_browse_idx", "observability_assets_current_scope_kind_browse_idx"},
		},
		{
			name: "graph_bound_pk_lookup",
			filter: obsassets.AssetFilter{
				Match: obsassets.AssetMatch{
					AssetKinds:   []string{"dashboard"},
					WorkloadID:   "wl-checkout",
					HasBoundKeys: true,
					BoundKeys: []obsassets.AssetKey{
						{ScopeID: "obs:plan-scope:01", AssetID: "dashboard:inst-01:uid-0000"},
						{ScopeID: "obs:plan-scope:02", AssetID: "dashboard:inst-02:uid-0008"},
					},
				},
				Grant: allGrant,
				Limit: 51,
			},
			indexes: []string{"observability_assets_current_pkey", "observability_assets_current_scope_kind_browse_idx"},
		},
	}

	for _, tc := range cases {
		query, args, err := obsassets.BuildListAssetsQuery(tc.filter)
		if err != nil {
			t.Fatalf("%s build query: %v", tc.name, err)
		}
		plan := explainObsJSON(ctx, t, db, tc.name, query, args...)
		assertObsUsesIndex(t, tc.name, plan, tc.indexes...)
		assertObsNoSeqScan(t, tc.name, plan)
	}

	lookupQuery, lookupArgs, err := obsassets.BuildLookupAssetsQuery(obsassets.AssetLookup{
		Keys: []obsassets.AssetKey{
			{ScopeID: "obs:plan-scope:00", AssetID: "dashboard:inst-00:uid-0000"},
			{ScopeID: "obs:plan-scope:01", AssetID: "alert_rule:inst-01:uid-0001"},
		},
		Grant: allGrant,
		Limit: 25,
	})
	if err != nil {
		t.Fatalf("lookup build query: %v", err)
	}
	plan := explainObsJSON(ctx, t, db, "lookup_assets_by_key", lookupQuery, lookupArgs...)
	assertObsUsesIndex(t, "lookup_assets_by_key", plan, "observability_assets_current_pkey")
	assertObsNoSeqScan(t, "lookup_assets_by_key", plan)
}
