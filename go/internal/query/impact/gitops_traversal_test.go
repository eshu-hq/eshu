// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// gitopsHubBlastGraph fakes the graph reads behind a repository blast-radius
// request for a GitOps hub repository (iac-eks-argocd shape): consumer
// repositories reach the hub through incoming GitOps/IaC edges, deployment
// targets sit on the hub's outgoing edges, and Crossplane claim repositories
// reach it through the XRD it defines. Rows key off the widened traversal
// shapes, so the pre-fix DEPENDS_ON-only queries match nothing here.
func gitopsHubBlastGraph(t *testing.T) graph.FakeGraphReader {
	t.Helper()
	return graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY") && strings.Contains(cypher, "s.name CONTAINS"):
				return []map[string]any{
					{"repo": "tenant-claims", "repo_id": "repo-tenant-claims", "hops": int64(1), "claim": "db-claim"},
				}, nil
			case strings.Contains(cypher, "<-[:DEPENDS_ON|DEPLOYS_FROM"):
				return []map[string]any{
					{"repo": "orders-api", "repo_id": "repo-orders", "hops": int64(1)},
					{"repo": "iac-eks-argocd", "repo_id": "repo-hub", "hops": int64(2)},
				}, nil
			case strings.Contains(cypher, "-[:DEPENDS_ON|DEPLOYS_FROM") && strings.Contains(cypher, "]->(a:Repository)"):
				return []map[string]any{
					{"repo": "orders-api", "repo_id": "repo-orders", "hops": int64(2)},
					{"repo": "platform-addons", "repo_id": "repo-addons", "hops": int64(1)},
				}, nil
			case strings.Contains(cypher, "CONTAINS]-(tier:Tier)"):
				return []map[string]any{}, nil
			default:
				t.Fatalf("unexpected cypher: %s", cypher)
				return nil, nil
			}
		},
	}
}

func TestBlastRadiusGitOpsHubRepositorySurfacesConsumersTargetsAndClaims(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Neo4j: gitopsHubBlastGraph(t)}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/blast-radius",
		bytes.NewBufferString(`{"target":"iac-eks-argocd","target_type":"repository"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		AffectedCount int `json:"affected_count"`
		Affected      []struct {
			Repo string `json:"repo"`
			Hops int    `json:"hops"`
		} `json:"affected"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, w.Body.String())
	}
	// orders-api (incoming, hop 1 wins over outgoing hop 2), platform-addons
	// (outgoing target), tenant-claims (Crossplane consumer). The hub itself
	// (reached through a 2-hop cycle) must be excluded.
	if resp.AffectedCount != 3 {
		t.Fatalf("affected_count = %d, want 3 (body %s)", resp.AffectedCount, w.Body.String())
	}
	wantOrder := []string{"orders-api", "platform-addons", "tenant-claims"}
	for i, want := range wantOrder {
		if got := resp.Affected[i].Repo; got != want {
			t.Fatalf("affected[%d] = %q, want %q (deterministic hops, repo order)", i, got, want)
		}
	}
	if got := resp.Affected[0].Hops; got != 1 {
		t.Fatalf("orders-api hops = %d, want 1 (min hop across directions)", got)
	}
}

func TestBlastRadiusRepositoryQueriesTraverseGitOpsEdgeSet(t *testing.T) {
	t.Parallel()

	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	queries := map[string]string{
		"repository incoming": BlastRadiusRepositoryQuery(unscoped),
		"repository outgoing": BlastRadiusRepositoryOutgoingQuery(unscoped),
		"dependents incoming": blastRadiusDependentsByIDQuery(unscoped),
		"dependents outgoing": BlastRadiusDependentsOutgoingByIDQuery(unscoped),
	}
	for name, q := range queries {
		for _, edge := range []string{"DEPENDS_ON", "DEPLOYS_FROM", "DISCOVERS_CONFIG_IN", "PROVISIONS_DEPENDENCY_FOR", "USES_MODULE", "READS_CONFIG_FROM", "CORRELATES_DEPLOYABLE_UNIT"} {
			if !strings.Contains(q, edge) {
				t.Errorf("%s query must traverse %s: %s", name, edge, q)
			}
		}
		if !strings.Contains(q, "*1..5") || !strings.Contains(q, "min(length(path)) AS hops") {
			t.Errorf("%s query must keep bounded typed traversal with min-hop: %s", name, q)
		}
		if !strings.Contains(q, "ORDER BY hops, repo, repo_id") {
			t.Errorf("%s query must order deterministically by hops, repo, repo_id: %s", name, q)
		}
		if !strings.Contains(q, "a <> s") {
			t.Errorf("%s query must exclude the anchor repository itself: %s", name, q)
		}
	}
	xrd := BlastRadiusRepositoryCrossplaneQuery(unscoped)
	for _, want := range []string{"REPO_CONTAINS", "CrossplaneXRD", "SATISFIED_BY", "K8sResource", "min(claim.name) AS claim", "impacted <> s"} {
		if !strings.Contains(xrd, want) {
			t.Errorf("repository crossplane query must contain %q: %s", want, xrd)
		}
	}
}

func TestChangeSurfaceRepositoryConsumersTraverseGitOpsEdgeSet(t *testing.T) {
	t.Parallel()

	for _, edge := range []string{"DEPENDS_ON", "DEPLOYS_FROM", "DISCOVERS_CONFIG_IN", "PROVISIONS_DEPENDENCY_FOR", "USES_MODULE", "READS_CONFIG_FROM", "CORRELATES_DEPLOYABLE_UNIT"} {
		if !strings.Contains(changeSurfaceRepositoryConsumersCypher, edge) {
			t.Errorf("consumers cypher must traverse %s: %s", edge, changeSurfaceRepositoryConsumersCypher)
		}
	}
	// Consumer branch accepts every repository impact edge type; the outgoing
	// branch still rejects pure upstream dependency edges but allows GitOps
	// deployment edges a hub repository originates.
	for _, edge := range []string{"DEPLOYS_FROM", "DISCOVERS_CONFIG_IN", "PROVISIONS_DEPENDENCY_FOR", "CORRELATES_DEPLOYABLE_UNIT", "USES_MODULE"} {
		if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: edge}}, true) {
			t.Errorf("consumer branch must accept %s paths", edge)
		}
	}
	if changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "USES_MODULE"}}, false) {
		t.Error("outgoing branch must reject upstream USES_MODULE paths")
	}
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "DEPLOYS_FROM"}}, false) {
		t.Error("outgoing branch must accept hub-originated DEPLOYS_FROM paths")
	}
	// Crossplane consumer rows are admitted on the consumer branch.
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{{relType: "SATISFIED_BY"}}, true) {
		t.Error("consumer branch must accept SATISFIED_BY consumer paths")
	}
}

// TestBlastRadiusIsolatedRepositoryStaysZero is the negative case: a
// repository with no dependency, GitOps, or Crossplane edges still reports
// affected_count 0 rather than a fabricated surface.
func TestBlastRadiusIsolatedRepositoryStaysZero(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReader{
			RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return []map[string]any{}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/blast-radius",
		bytes.NewBufferString(`{"target":"isolated-repo","target_type":"repository"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"affected_count":0`)) {
		t.Fatalf("isolated repository must report affected_count 0: %s", w.Body.String())
	}
}

// TestChangeSurfaceGitOpsConsumerAndCrossplaneRowsSurface proves the merged
// change-surface traversal returns a GitOps consumer reached through an
// incoming DEPLOYS_FROM edge and a Crossplane claim consumer reached through
// the XRD linkage, both of which the DEPENDS_ON-only consumers read missed.
func TestChangeSurfaceGitOpsConsumerAndCrossplaneRowsSurface(t *testing.T) {
	t.Parallel()

	row := func(id, name, relType string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "labels": []any{"Repository"}, "repo_id": id, "depth": int64(1),
			"rels": []any{map[string]any{"type": relType, "properties": map[string]any{"reason": "fixture"}}},
		}
	}
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SATISFIED_BY"):
				claim := row("repository:tenant-claims", "tenant-claims", "SATISFIED_BY")
				claim["rels"] = []any{
					map[string]any{"type": "REPO_CONTAINS", "properties": map[string]any{}},
					map[string]any{"type": "SATISFIED_BY", "properties": map[string]any{"reason": "fixture"}},
				}
				return []map[string]any{claim}, nil
			case strings.Contains(cypher, "<-[:DEPENDS_ON|DEPLOYS_FROM"):
				if strings.Contains(cypher, "*1..1") {
					return []map[string]any{row("repository:delivery-argocd", "delivery-argocd", "DEPLOYS_FROM")}, nil
				}
				return []map[string]any{}, nil
			default:
				return []map[string]any{}, nil
			}
		},
	}}
	target := ChangeSurfaceTargetCandidate{
		ID:     "repository:iac-eks-addons",
		Name:   "iac-eks-addons",
		Labels: []string{"Repository"},
		RepoID: "repository:iac-eks-addons",
	}
	rows, _, err := handler.FindChangeSurfaceImpactRows(
		t.Context(), target, "", 4, 10, querycontract.RepositoryAccessFilter{AllScopes: true},
	)
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows() error = %v", err)
	}
	ids := map[string]bool{}
	for _, r := range rows {
		ids[querycontract.StringVal(r, "id")] = true
	}
	if !ids["repository:delivery-argocd"] {
		t.Fatalf("gitops consumer repository missing from change surface: %#v", rows)
	}
	if !ids["repository:tenant-claims"] {
		t.Fatalf("crossplane consumer repository missing from change surface: %#v", rows)
	}
	if ids["repository:iac-eks-addons"] {
		t.Fatalf("change surface must not include the anchor repository itself: %#v", rows)
	}
}
