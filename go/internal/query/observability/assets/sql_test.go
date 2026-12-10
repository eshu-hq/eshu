// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"errors"
	"strings"
	"testing"
)

func TestFormatAssetIDMatchesReducerEncoding(t *testing.T) {
	t.Parallel()

	if got, want := FormatAssetID("dashboard", "graf-1", "uid-abc"), "dashboard:graf-1:uid-abc"; got != want {
		t.Errorf("simple = %q, want %q", got, want)
	}
	// Colon and percent escaping keeps git-declared source instances injective.
	a := FormatAssetID("dashboard", "repo:a/b", "c%1")
	b := FormatAssetID("dashboard", "repo", "a/b:c%1")
	if a == b {
		t.Fatalf("FormatAssetID collided: %q == %q", a, b)
	}
	if a != "dashboard:repo%3Aa/b:c%251" {
		t.Errorf("escaped = %q, want dashboard:repo%%3Aa/b:c%%251", a)
	}
}

func TestBuildListAssetsQueryShapes(t *testing.T) {
	t.Parallel()

	t.Run("single_kind_fleet_browse_unscoped", func(t *testing.T) {
		q, args, err := BuildListAssetsQuery(AssetFilter{
			Match: AssetMatch{
				AssetKinds:  DashboardAssetKinds,
				Provider:    "grafana",
				ServiceName: "checkout",
				Namespace:   "prod",
				State:       "firing",
				Severity:    "critical",
				ScopeID:     "scope-1",
				Query:       "100%_cpu",
			},
			Grant: AssetGrant{AllScopes: true},
			After: &AssetKeyset{
				AssetKind:        "dashboard",
				Provider:         "grafana",
				SourceInstanceID: "graf-1",
				Title:            "CPU",
				AssetID:          "dashboard:graf-1:cpu",
				ScopeID:          "scope-1",
			},
			Limit: 51,
		})
		if err != nil {
			t.Fatalf("BuildListAssetsQuery() error = %v", err)
		}
		for _, want := range []string{
			"FROM observability_assets_current",
			"asset_kind = $1",
			"scope_id = $2",
			"provider = $3",
			"service_name = $4 AND service_name <> ''",
			"namespace = $5 AND namespace <> ''",
			"state = $6 AND state <> ''",
			"severity = $7 AND severity <> ''",
			"(title ILIKE $8 OR name ILIKE $8)",
			"(asset_kind, provider, source_instance_id, title, asset_id, scope_id) > ($9, $10, $11, $12, $13, $14)",
			"ORDER BY asset_kind, provider, source_instance_id, title, asset_id, scope_id",
			"LIMIT $15",
		} {
			if !strings.Contains(q, want) {
				t.Errorf("query missing %q:\n%s", want, q)
			}
		}
		if strings.Contains(q, "WITH bound AS MATERIALIZED") {
			t.Errorf("unbounded browse query must not materialize CTE:\n%s", q)
		}
		if args[7] != `%100\%\_cpu%` {
			t.Errorf("escaped LIKE arg = %#v, want %%100\\%%\\_cpu%%", args[7])
		}
		if args[len(args)-1] != 51 {
			t.Errorf("limit arg = %#v, want 51", args[len(args)-1])
		}
	})

	t.Run("multi_kind_scoped_and_graph_bound_materializes_cte", func(t *testing.T) {
		q, args, err := BuildListAssetsQuery(AssetFilter{
			Match: AssetMatch{
				AssetKinds:   RuleAssetKinds,
				HasBoundKeys: true,
				BoundKeys: []AssetKey{
					{ScopeID: "scope-1", AssetID: "alert_rule:inst:r1"},
					{ScopeID: "scope-2", AssetID: "alert_rule:inst:r2"},
				},
			},
			Grant: AssetGrant{
				AllowedRepositoryIDs: []string{"repo-1"},
				AllowedScopeIDs:      []string{"scope-1"},
			},
			Limit: 26,
		})
		if err != nil {
			t.Fatalf("BuildListAssetsQuery() error = %v", err)
		}
		for _, want := range []string{
			"WITH bound AS MATERIALIZED (",
			"scope_id = ANY($1) AND asset_id = ANY($2) AND scope_id || chr(31) || asset_id = ANY($3)",
			"asset_kind = ANY($4)",
			"(scope_id = ANY($5) OR scope_id = ANY($6))",
			"ORDER BY asset_kind, provider, source_instance_id, title, asset_id, scope_id",
			"LIMIT $7",
		} {
			if !strings.Contains(q, want) {
				t.Errorf("query missing %q:\n%s", want, q)
			}
		}
		if len(args) != 7 {
			t.Errorf("len(args) = %d, want 7", len(args))
		}
	})

	t.Run("empty_bound_keys_fails_closed", func(t *testing.T) {
		_, _, err := BuildListAssetsQuery(AssetFilter{
			Match: AssetMatch{
				AssetKinds:   DashboardAssetKinds,
				HasBoundKeys: true,
				BoundKeys:    nil,
			},
			Grant: AssetGrant{AllScopes: true},
			Limit: 10,
		})
		if !errors.Is(err, errInvalidAssetFilter) {
			t.Fatalf("err = %v, want errInvalidAssetFilter", err)
		}
	})
}

func TestBuildLookupAssetsQueryShapes(t *testing.T) {
	t.Parallel()

	t.Run("by_keys_materializes_cte", func(t *testing.T) {
		q, args, err := BuildLookupAssetsQuery(AssetLookup{
			Keys:       []AssetKey{{ScopeID: "s1", AssetID: "dashboard:g:d1"}},
			AssetKinds: DashboardAssetKinds,
			Grant:      AssetGrant{AllowedScopeIDs: []string{"s1"}},
			Limit:      26,
		})
		if err != nil {
			t.Fatalf("BuildLookupAssetsQuery() error = %v", err)
		}
		for _, want := range []string{
			"WITH bound AS MATERIALIZED (",
			"scope_id = ANY($1) AND asset_id = ANY($2) AND scope_id || chr(31) || asset_id = ANY($3)",
			"asset_kind = $4",
			"(scope_id = ANY($5) OR scope_id = ANY($6))",
			"LIMIT $7",
		} {
			if !strings.Contains(q, want) {
				t.Errorf("query missing %q:\n%s", want, q)
			}
		}
		if len(args) != 7 {
			t.Errorf("len(args) = %d, want 7", len(args))
		}
	})

	t.Run("by_asset_id_and_scope", func(t *testing.T) {
		q, args, err := BuildLookupAssetsQuery(AssetLookup{
			AssetID: "dashboard:g:d1",
			ScopeID: "s1",
			Grant:   AssetGrant{AllScopes: true},
			Limit:   5,
		})
		if err != nil {
			t.Fatalf("BuildLookupAssetsQuery() error = %v", err)
		}
		if strings.Contains(q, "WITH bound AS MATERIALIZED") {
			t.Errorf("asset_id lookup should not materialize CTE:\n%s", q)
		}
		if !strings.Contains(q, "asset_id = $1") || !strings.Contains(q, "scope_id = $2") || len(args) != 3 {
			t.Errorf("unexpected query/args:\n%s\n%#v", q, args)
		}
	})

	t.Run("missing_keys_and_asset_id_fails", func(t *testing.T) {
		if _, _, err := BuildLookupAssetsQuery(AssetLookup{Grant: AssetGrant{AllScopes: true}, Limit: 5}); !errors.Is(err, errInvalidAssetFilter) {
			t.Fatalf("err = %v, want errInvalidAssetFilter", err)
		}
	})
}
