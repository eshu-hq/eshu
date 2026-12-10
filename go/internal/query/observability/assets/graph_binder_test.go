// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type recordedGraphCall struct {
	cypher string
	params map[string]any
}

type fakeGraphQuery struct {
	calls   []recordedGraphCall
	handler func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (f *fakeGraphQuery) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	f.calls = append(f.calls, recordedGraphCall{cypher: cypher, params: cp})
	if f.handler != nil {
		return f.handler(cypher, params)
	}
	return nil, nil
}

func (f *fakeGraphQuery) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := f.Run(context.Background(), cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestNewGraphAssetBinderNilReturnsNil(t *testing.T) {
	t.Parallel()
	if got := NewGraphAssetBinder(nil); got != nil {
		t.Fatalf("NewGraphAssetBinder(nil) = %#v, want nil", got)
	}
}

func TestGraphAssetBinderWorkloadBindingsAndTruncation(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if !strings.Contains(cypher, "WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids") {
				t.Errorf("missing fail-closed grant predicate in cypher:\n%s", cypher)
			}
			if params["workload_id"] != "wl-checkout" {
				t.Errorf("workload_id param = %#v, want wl-checkout", params["workload_id"])
			}
			switch {
			case strings.Contains(cypher, "OBSERVES_WORKLOAD") && strings.Contains(cypher, "(w:Workload"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "graf-1", "provider_uid": "dash-1"},
				}, nil
			case strings.Contains(cypher, "MONITORS_WORKLOAD") && strings.Contains(cypher, "(w:KubernetesWorkload"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "graf-1", "provider_uid": "rule-1"},
				}, nil
			case strings.Contains(cypher, "LOGS_FOR") && strings.Contains(cypher, "(w:Workload"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "loki-1", "provider_uid": "stream-1"},
				}, nil
			case strings.Contains(cypher, "TRACES_WORKLOAD") && strings.Contains(cypher, "(w:Workload"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "tempo-1", "provider_uid": "prod/checkout", "service_name": "checkout"},
				}, nil
			}
			return nil, nil
		},
	}

	binder := GraphAssetBinder{Graph: graph}
	grant := AssetGrant{AllowedScopeIDs: []string{"scope-1"}}

	// Kind-filtered binding runs only dashboard statements (2: Workload + KubernetesWorkload).
	dashOnly, err := binder.BindWorkloadAssets(context.Background(), "wl-checkout", grant, DashboardAssetKinds, 50)
	if err != nil {
		t.Fatalf("BindWorkloadAssets(dashboards) error = %v", err)
	}
	if len(graph.calls) != 2 {
		t.Fatalf("dashboard-only calls = %d, want 2", len(graph.calls))
	}
	wantDash := []AssetKey{{ScopeID: "scope-1", AssetID: FormatAssetID(AssetKindDashboard, "graf-1", "dash-1")}}
	if !slices.Equal(dashOnly.Keys, wantDash) || dashOnly.Truncated || dashOnly.NotGranted {
		t.Fatalf("dashOnly = %+v, want %+v", dashOnly, wantDash)
	}

	// All kinds runs all 8 statements and resolves both provider_uid and service_name keys for TempoService.
	graph.calls = nil
	all, err := binder.BindWorkloadAssets(context.Background(), "wl-checkout", grant, nil, 50)
	if err != nil {
		t.Fatalf("BindWorkloadAssets(all) error = %v", err)
	}
	if len(graph.calls) != 8 {
		t.Fatalf("all-kind calls = %d, want 8", len(graph.calls))
	}
	if len(all.Keys) != 5 {
		t.Fatalf("all keys = %+v (len %d), want 5", all.Keys, len(all.Keys))
	}

	// Limit truncation bounds keys and sets Truncated=true.
	bounded, err := binder.BindWorkloadAssets(context.Background(), "wl-checkout", grant, nil, 2)
	if err != nil {
		t.Fatalf("BindWorkloadAssets(limit=2) error = %v", err)
	}
	if len(bounded.Keys) != 2 || !bounded.Truncated {
		t.Fatalf("bounded = %+v, want len=2 truncated=true", bounded)
	}
}

func TestGraphAssetBinderGrantFailClosed(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{
		handler: func(string, map[string]any) ([]map[string]any, error) {
			t.Fatal("graph must not be queried when grant is empty or excludes repo")
			return nil, nil
		},
	}
	binder := GraphAssetBinder{Graph: graph}
	ctx := context.Background()

	b, err := binder.BindWorkloadAssets(ctx, "wl-1", AssetGrant{}, nil, 10)
	if err != nil || !b.NotGranted || len(b.Keys) != 0 {
		t.Fatalf("empty grant workload = (%+v, %v), want NotGranted", b, err)
	}
	b, err = binder.BindRepoAssets(ctx, "repo-secret", AssetGrant{AllowedRepositoryIDs: []string{"repo-other"}}, nil, 10)
	if err != nil || !b.NotGranted || len(b.Keys) != 0 {
		t.Fatalf("ungranted repo = (%+v, %v), want NotGranted", b, err)
	}
	b, err = binder.BindPagerDutyServiceAssets(ctx, "PSVC1", AssetGrant{}, nil, 10)
	if err != nil || !b.NotGranted || len(b.Keys) != 0 {
		t.Fatalf("empty grant pagerduty = (%+v, %v), want NotGranted", b, err)
	}
	calls, err := binder.ListRepoObservedCalls(ctx, "repo-secret", AssetGrant{AllowedRepositoryIDs: []string{"repo-other"}}, 10)
	if err != nil || !calls.NotGranted || len(calls.Calls) != 0 {
		t.Fatalf("ungranted repo observed calls = (%+v, %v), want NotGranted", calls, err)
	}
}

func TestGraphAssetBinderRepoAndPagerDutyAndObservedCalls(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "DOCUMENTED_IN"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "mimir-1", "provider_uid": "rule-doc"},
				}, nil
			case strings.Contains(cypher, "OWNED_BY_REPO") && strings.Contains(cypher, "PAGES_SERVICE"):
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "graf-1", "provider_uid": "rule-pd"},
				}, nil
			case strings.Contains(cypher, "PAGES_SERVICE") && strings.Contains(cypher, "$service_uids"):
				uids, _ := params["service_uids"].([]string)
				if !slices.Contains(uids, "PSVC123") || !slices.Contains(uids, pagerdutyServiceNodeUID("PSVC123")) {
					t.Errorf("service_uids = %#v, want both raw and derived uid", uids)
				}
				return []map[string]any{
					{"scope_id": "scope-1", "source_instance_id": "graf-1", "provider_uid": "rule-pd"},
				}, nil
			case strings.Contains(cypher, "OBSERVED_CALLS") && strings.Contains(cypher, "(src:TempoService)-[:OBSERVED_CALLS]->(dst:TempoService)"):
				return []map[string]any{
					{
						"source_service": "checkout", "source_namespace": "prod",
						"target_service": "payments", "target_namespace": "prod",
						"source_instance_id": "tempo-1",
					},
				}, nil
			case strings.Contains(cypher, "OBSERVED_CALLS") && strings.Contains(cypher, "(dst:TempoService)<-[:OBSERVED_CALLS]-(src:TempoService)"):
				return []map[string]any{
					{
						"source_service": "gateway", "source_namespace": "prod",
						"target_service": "checkout", "target_namespace": "prod",
						"source_instance_id": "tempo-1",
					},
				}, nil
			}
			return nil, nil
		},
	}

	binder := GraphAssetBinder{Graph: graph}
	grant := AssetGrant{AllScopes: true}

	repoRes, err := binder.BindRepoAssets(context.Background(), "repo-1", grant, RuleAssetKinds, 50)
	if err != nil {
		t.Fatalf("BindRepoAssets() error = %v", err)
	}
	if len(repoRes.Keys) != 2 {
		t.Fatalf("repo keys = %+v, want 2 (DOCUMENTED_IN + OWNED_BY_REPO->PAGES_SERVICE)", repoRes.Keys)
	}

	pdRes, err := binder.BindPagerDutyServiceAssets(context.Background(), "PSVC123", grant, RuleAssetKinds, 50)
	if err != nil {
		t.Fatalf("BindPagerDutyServiceAssets() error = %v", err)
	}
	if len(pdRes.Keys) != 1 || pdRes.Keys[0].AssetID != FormatAssetID(AssetKindAlertRule, "graf-1", "rule-pd") {
		t.Fatalf("pd keys = %+v, want rule-pd", pdRes.Keys)
	}

	calls, err := binder.ListWorkloadObservedCalls(context.Background(), "wl-1", grant, 10)
	if err != nil {
		t.Fatalf("ListWorkloadObservedCalls() error = %v", err)
	}
	if len(calls.Calls) != 2 || calls.Calls[0].Direction != "inbound" || calls.Calls[1].Direction != "outbound" {
		t.Fatalf("observed calls = %+v, want inbound + outbound sorted", calls.Calls)
	}
}

func TestGraphAssetBinderPropagatesGraphErrorAndNilGraph(t *testing.T) {
	t.Parallel()

	if _, err := (GraphAssetBinder{}).BindWorkloadAssets(context.Background(), "wl-1", AssetGrant{AllScopes: true}, nil, 10); !errors.Is(err, errGraphBinderUnconfigured) {
		t.Fatalf("nil graph err = %v, want errGraphBinderUnconfigured", err)
	}

	boom := errors.New("neo4j timeout")
	binder := GraphAssetBinder{Graph: &fakeGraphQuery{
		handler: func(string, map[string]any) ([]map[string]any, error) { return nil, boom },
	}}
	if _, err := binder.BindPagerDutyServiceAssets(context.Background(), "PSVC1", AssetGrant{AllScopes: true}, nil, 10); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
}

func cypherTexts(stmts []bindingStmt) []string {
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		out = append(out, s.cypher)
	}
	return out
}

func TestExportedCypherHelpersContainGrantGuards(t *testing.T) {
	t.Parallel()

	for name, stmts := range map[string][]string{
		"workload":  cypherTexts(workloadBindingStmts),
		"repo":      cypherTexts(repoBindingStmts),
		"pagerduty": cypherTexts(pagerDutyServiceBindingStmts),
		"incident":  cypherTexts(incidentTriggerRuleStmts),
	} {
		if len(stmts) == 0 {
			t.Fatalf("%s returned no cypher statements", name)
		}
		for i, stmt := range stmts {
			if !strings.Contains(stmt, "$all_scopes") || !strings.Contains(stmt, "$grant_ids") || !strings.Contains(stmt, "LIMIT $limit") {
				t.Errorf("%s[%d] missing grant or limit guard:\n%s", name, i, stmt)
			}
		}
	}
}
