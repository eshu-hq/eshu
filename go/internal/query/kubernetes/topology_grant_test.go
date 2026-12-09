// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// TestTopologyHopGrantRules pins the ownership rule each neighbor label is
// admitted by. A CloudResource, DNSRecord, Repository or WorkloadInstance
// neighbor must never fall through to the bridge edge's scope.
func TestTopologyHopGrantRules(t *testing.T) {
	t.Parallel()
	want := map[string]hopGrant{
		"MATCH (a)-[:SCHEDULED_ON]->(:KubernetesNode)-[rl:BACKED_BY]->(m:CloudResource)":                grantCloudResource,
		"MATCH (a)<-[:SELECTS_POD]-(:KubernetesService)-[rl:EXPOSED_VIA]->(m:DNSRecord)":                grantDNSRecord,
		"MATCH (a)<-[:SYNCS_RESOURCE]-(:KubernetesGitOpsApplication)-[rl:DEPLOYS_FROM]->(m:Repository)": grantRepository,
		"MATCH (a)-[rl:BINDS_LIVE_WORKLOAD]->(m:WorkloadInstance)":                                      grantWorkloadInstance,
		"MATCH (a)-[rl:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(m:SecretsIAMServiceAccount)":                 grantNodeScope,
		"MATCH (a)-[rl:RUNS_IMAGE]->(m)":                                                                grantClusterEdge,
		"MATCH (a)<-[rl:SELECTS_POD]-(m:KubernetesService)":                                             grantClusterEdge,
		"MATCH (a)-[rl:OWNS_WORKLOAD]->(m:KubernetesWorkload)":                                          grantClusterEdge,
		"MATCH (m:KubernetesNamespace {cluster_id: a.cluster_id}) WHERE m.namespace = a.namespace":      grantAnchor,
	}
	got := map[string]hopGrant{}
	for _, h := range topologyHops[labelWorkload] {
		got[h.pattern] = grantOf(h)
	}
	for pattern, rule := range want {
		if r, ok := got[pattern]; !ok || r != rule {
			t.Errorf("%s: grant rule = %d (present %v), want %d", pattern, r, ok, rule)
		}
	}
	for label, hops := range topologyHops {
		for _, h := range hops {
			switch neighborLabel(h.pattern) {
			case "CloudResource", "DNSRecord", "Repository", "WorkloadInstance":
				if grantOf(h) == grantClusterEdge {
					t.Errorf("%s %v admits an owned neighbor by its edge scope", label, h.path)
				}
			}
		}
	}
}

// TestTopologyGrantFiltersBeforeLimit pins that every granted branch filters
// by its rule before ORDER BY ... LIMIT, and that the withheld branch counts
// with the same predicate and skips expansion for an unscoped caller.
func TestTopologyGrantFiltersBeforeLimit(t *testing.T) {
	t.Parallel()
	for label, hops := range topologyHops {
		statements := TopologyCypherFor(label)
		for i, h := range hops {
			stmt := statements[i]
			rule := grantOf(h)
			if rule == grantAnchor {
				if strings.Contains(stmt, "$grant_ids") || !strings.HasSuffix(stmt, "RETURN neighbors, 0 AS withheld") {
					t.Errorf("%s %v property-match hop:\n%s", label, h.path, stmt)
				}
				continue
			}
			predicate := grantPredicates[rule]
			admit := strings.Index(stmt, "($all_scopes OR "+predicate+")")
			limit := strings.Index(stmt, "LIMIT $limit")
			if admit < 0 || limit < 0 || admit > limit {
				t.Errorf("%s %v grant does not run before LIMIT:\n%s", label, h.path, stmt)
				continue
			}
			withheld := stmt[limit:]
			if !strings.Contains(withheld, "WITH a WHERE NOT $all_scopes\n  "+h.pattern) ||
				!strings.Contains(withheld, predicate+" AS admitted") ||
				!strings.Contains(withheld, "NONE(x IN admissions WHERE x)") {
				t.Errorf("%s %v withheld branch differs from the granted branch:\n%s", label, h.path, stmt)
			}
		}
	}
}

// TestTopologyGrantPredicatesFollowOwnership pins each rule's predicate to
// the ownership contract it mirrors (query/impact/ownership).
func TestTopologyGrantPredicatesFollowOwnership(t *testing.T) {
	t.Parallel()
	for rule, fragments := range map[hopGrant][]string{
		grantCloudResource: {
			// #12427: the source cloud scope stamped by the canonical writers,
			// matched like the Postgres cloud read model's fact.scope_id arm.
			"((coalesce(m.scope_id, '') <> '' AND coalesce(m.scope_id, '') IN $allowed_scope_ids) OR EXISTS {",
			"(m)<-[:USES]-(owner:WorkloadInstance)", "owner.repo_id IN $grant_ids",
		},
		grantWorkloadInstance: {"m.repo_id", "(m)-[:DEPLOYMENT_SOURCE]->(r:Repository)", "r.id IN $grant_ids"},
		grantDNSRecord: {
			"m.scope_id, '') IN $allowed_scope_ids",
			"m.owning_repo_id IN $allowed_repository_ids",
			"coalesce(m.owning_repo_id, '') = '' AND EXISTS { MATCH (m)-[:ROUTES_TO]->(:CloudResource)<-[:USES]-(owner:WorkloadInstance)",
		},
		grantRepository:  {"m.id, '') IN $grant_ids"},
		grantNodeScope:   {"m.scope_id, '') IN $grant_ids"},
		grantClusterEdge: {"rl.scope_id, '') IN $grant_ids"},
	} {
		for _, fragment := range fragments {
			if !strings.Contains(grantPredicates[rule], fragment) {
				t.Errorf("rule %d predicate %q lacks %q", rule, grantPredicates[rule], fragment)
			}
		}
	}
	if strings.Contains(grantPredicates[grantCloudResource], "rl.") {
		t.Error("CloudResource admitted by the Kubernetes bridge edge")
	}
	// No writer stamps CloudResource.owning_repo_id (#12427 audit), so the
	// CloudResource rule must not carry an arm that can never match.
	if strings.Contains(grantPredicates[grantCloudResource], "owning_repo_id") {
		t.Error("CloudResource rule carries an owning_repo_id arm with no canonical producer")
	}
}

func TestTopologyReadBindsTheCallerGrant(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller *auth.AuthContext
		all    bool
		ids    []string
	}{
		"scoped":   {&auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope-a"}}, false, []string{"scope-a"}},
		"unscoped": {nil, true, []string{}},
	} {
		graph := &fakeGraph{}
		rows := []ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1")}
		w, _ := serve(t, topologyHandler(rows, graph), "/api/v0/kubernetes/topology/o1", tc.caller)
		if w.Code != http.StatusOK || len(graph.params) != len(topologyHops[labelWorkload]) {
			t.Fatalf("%s: status=%d statements=%d", name, w.Code, len(graph.params))
		}
		for _, p := range graph.params {
			if p[paramAllScopes] != tc.all || !reflect.DeepEqual(p[paramGrantIDs], tc.ids) {
				t.Fatalf("%s: grant params = %v", name, p)
			}
			if p[paramAllowedScopes] == nil || p[paramAllowedRepoIDs] == nil {
				t.Fatalf("%s: nil grant list makes IN null: %v", name, p)
			}
		}
	}
}

func TestGraphParamsUnionAndCleanIDs(t *testing.T) {
	t.Parallel()
	g := ResourceGrant{AllowedScopeIDs: []string{" s2 ", "", "   ", "s1", "s2"}, AllowedRepositoryIDs: []string{" r1 ", "s1"}}
	p := g.graphParams(map[string]any{})
	if !reflect.DeepEqual(p[paramGrantIDs], []string{"r1", "s1", "s2"}) ||
		!reflect.DeepEqual(p[paramAllowedScopes], []string{"s1", "s2"}) ||
		!reflect.DeepEqual(p[paramAllowedRepoIDs], []string{"r1", "s1"}) || p[paramAllScopes] != false {
		t.Fatalf("params = %v", p)
	}
	if g.allowsID("") || g.allowsID("   ") || !g.allowsID("r1") || !g.allowsID(" r1 ") || !g.allowsID("s2") || !g.allowsID("s2 ") || g.allowsID("r9") {
		t.Fatal("allowsID disagrees with the grant union")
	}
	if !(ResourceGrant{AllScopes: true}).allowsID("anything") {
		t.Fatal("unscoped grant must allow every id")
	}
}

// TestBindRepoLiveObjectsUngrantedRepoReadsNothing pins that an ungranted
// repository runs no graph statement, so the binding size never discloses it.
func TestBindRepoLiveObjectsUngrantedRepoReadsNothing(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{}
	reader := GraphTopologyReader{Graph: graph}
	binding, err := reader.BindRepoLiveObjects(context.Background(), "repo-1", ResourceGrant{AllowedScopeIDs: []string{"scope-a"}}, 10)
	if err != nil || !binding.NotGranted || len(binding.Keys) != 0 || len(graph.seen) != 0 {
		t.Fatalf("binding=%+v err=%v statements=%d", binding, err, len(graph.seen))
	}
	if _, err := reader.BindRepoLiveObjects(context.Background(), "repo-1", ResourceGrant{AllowedRepositoryIDs: []string{"repo-1"}}, 10); err != nil {
		t.Fatal(err)
	}
	if len(graph.seen) != 2 {
		t.Fatalf("granted repo statements = %d, want 2", len(graph.seen))
	}
	for _, stmt := range graph.seen {
		where := strings.Index(stmt, "WHERE $all_scopes OR coalesce(")
		if where < 0 || where > strings.Index(stmt, "LIMIT $limit") {
			t.Fatalf("binding grant does not run before LIMIT:\n%s", stmt)
		}
	}
}

// TestResourcesUngrantedRepoBindingKeepsOwningRepoRows pins that a repo_id
// the caller holds no grant on still lists the caller's own owning_repo_id
// rows and reports the GitOps binding as not granted, with no graph read.
func TestResourcesUngrantedRepoBindingKeepsOwningRepoRows(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{}
	reader := GraphTopologyReader{Graph: graph}
	scoped := &auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope-a"}}
	for _, target := range []string{
		"/api/v0/kubernetes/resources?limit=5&repo_id=repo-1",
		"/api/v0/kubernetes/resources/summary?limit=5&group_by=kind&repo_id=repo-1",
	} {
		store := &fakeLiveObjectStore{rows: []ResourceRow{liveRow("c1", "n", "Deployment", "api", "o1")}}
		w, body := serve(t, &Handler{LiveObjects: store, RepoBinder: reader}, target, scoped)
		if w.Code != http.StatusOK || store.calls != 1 {
			t.Fatalf("%s: status=%d store calls=%d body=%s", target, w.Code, store.calls, w.Body.String())
		}
		if omissions := fmt.Sprint(body["truth"]); !strings.Contains(omissions, omissionRepoBindingNotGranted) {
			t.Fatalf("%s: omissions = %s", target, omissions)
		}
	}
	if len(graph.seen) != 0 {
		t.Fatalf("ungranted repo ran %d graph statements", len(graph.seen))
	}
}

func TestCleanIDsTrimsWhitespaceAndDropsBlank(t *testing.T) {
	t.Parallel()
	got := cleanIDs([]string{"", "   ", " aws:scope-a ", "aws:scope-a", "\taws:scope-b\n"})
	want := []string{"aws:scope-a", "aws:scope-b"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("cleanIDs() = %v, want %v", got, want)
	}
}
