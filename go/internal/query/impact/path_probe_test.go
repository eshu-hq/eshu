// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// assertNoImpactLabelDisjunction fails when a by-id anchor uses the label
// disjunction (`A|B|C`), which matches zero rows on the pinned NornicDB build.
// Mirrors the deployment test helper for handler-level Cypher assertions;
// the disjunction constant itself stays home in deployment. See #6060.
func assertNoImpactLabelDisjunction(t *testing.T, cypher string) {
	t.Helper()
	if strings.Contains(cypher, deployment.ImpactAnchorLabelDisjunction) {
		t.Fatalf("by-id anchor must use per-label inline-property anchors, not the label disjunction: %s", cypher)
	}
}

func TestExplainDependencyPathNullPathRecordOmitsPath(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "shortestPath") {
					// A non-nil record with null path columns (no path found).
					return map[string]any{"depth": nil, "ns": nil, "rels": nil}, nil
				}
				if _, ok := params["source_id"]; ok {
					return map[string]any{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}, nil
				}
				return map[string]any{"label": "Repository", "id": "repo:api", "name": "api", "labels": []any{"Repository"}}, nil
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path", bytes.NewBufferString(`{"source":"resource:queue","target":"repo:api"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.explainDependencyPath(rec, req)

	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if v, ok := data["path"]; ok && v != nil {
		t.Fatalf("path = %#v, want absent/null for a null shortestPath record", v)
	}
	if src, _ := data["source"].(map[string]any); querycontract.StringVal(src, "id") != "resource:queue" {
		t.Fatalf("source = %#v, want resolved resource:queue", data["source"])
	}
}

func TestExplainDependencyPathRejectsSameResolvedEndpoint(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		source       string
		target       string
		sourceLabel  string
		targetLabel  string
		labels       []any
		resolveCalls int
		detail       string
	}{
		{name: "same_id", source: "repo:api", target: "repo:api", detail: "source and target must differ"},
		{name: "name_alias", source: "api", target: "repo:api", resolveCalls: 2, detail: "source and target resolve to the same entity"},
		{name: "multilabel_name_alias", source: "api", target: "repo:api", sourceLabel: "Repository", targetLabel: "Workload", labels: []any{"Repository", "Workload"}, resolveCalls: 2, detail: "source and target resolve to the same entity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pathCalls := 0
			resolveCalls := 0
			handler := &Handler{
				Profile: querycontract.ProfileLocalAuthoritative,
				Neo4j: graph.FakeGraphReaderWithSingle{
					RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
						if strings.Contains(cypher, "shortestPath") {
							pathCalls++
							return nil, errors.New("The shortest path algorithm does not work when the start and end nodes are the same")
						}
						resolveCalls++
						label := tc.sourceLabel
						if strings.Contains(cypher, "target_id") {
							label = tc.targetLabel
						}
						if label == "" {
							label = "Repository"
						}
						labels := tc.labels
						if len(labels) == 0 {
							labels = []any{"Repository"}
						}
						return map[string]any{"label": label, "id": "repo:api", "name": "api", "labels": labels}, nil
					},
				},
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path",
				bytes.NewBufferString(`{"source":"`+tc.source+`","target":"`+tc.target+`"}`))
			rec := httptest.NewRecorder()
			handler.explainDependencyPath(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if pathCalls != 0 {
				t.Fatalf("shortestPath calls = %d, want 0", pathCalls)
			}
			if resolveCalls != tc.resolveCalls {
				t.Fatalf("anchor resolution calls = %d, want %d", resolveCalls, tc.resolveCalls)
			}
			if !strings.Contains(rec.Body.String(), tc.detail) {
				t.Fatalf("missing same-entity explanation: %s", rec.Body.String())
			}
		})
	}
}

func TestTraceResourceToCodeAnchorsResolvedLabel(t *testing.T) {
	t.Parallel()

	var resolveCypher, traversalCypher string
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
				resolveCypher = cypher
				return map[string]any{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}, nil
			},
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				if !strings.Contains(cypher, "MATCH path =") {
					return nil, nil
				}
				traversalCypher = cypher
				return []map[string]any{
					{"repo_id": "repo-a", "repo_name": "api", "depth": int64(1), "rels": []any{
						map[string]any{"type": "DEPENDS_ON", "properties": map[string]any{"confidence": 0.9, "reason": "import"}},
					}},
				}, nil
			},
		},
	}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/trace-resource-to-code",
		bytes.NewBufferString(`{"start":"resource:queue","max_depth":4,"limit":10}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.traceResourceToCode(rec, req)

	data := testutil.DecodeImpactEnvelopeData(t, rec)
	assertNoImpactLabelDisjunction(t, resolveCypher)
	assertNoImpactLabelDisjunction(t, traversalCypher)
	if !strings.Contains(traversalCypher, "(start:CloudResource {id: $start_id})") {
		t.Fatalf("traversal must anchor the resolved label inline: %s", traversalCypher)
	}
	if strings.Contains(traversalCypher, "MATCH (start) WHERE") {
		t.Fatalf("traversal must not anchor an unlabeled start node: %s", traversalCypher)
	}
	if !strings.Contains(traversalCypher, "(repo:Repository)") {
		t.Fatalf("repo target label must be preserved: %s", traversalCypher)
	}
	if !strings.Contains(traversalCypher, "LIMIT $limit") {
		t.Fatalf("server-side LIMIT must be preserved: %s", traversalCypher)
	}
	// Per-edge hop provenance is built in Go from relationships(path).
	paths, ok := data["paths"].([]any)
	if !ok || len(paths) != 1 {
		t.Fatalf("paths = %#v, want one path", data["paths"])
	}
	first, _ := paths[0].(map[string]any)
	hops, _ := first["hops"].([]any)
	if len(hops) != 1 {
		t.Fatalf("hops = %#v, want one hop from relationships(path)", first["hops"])
	}
	hop0, _ := hops[0].(map[string]any)
	if hop0["type"] != "DEPENDS_ON" || hop0["reason"] != "import" {
		t.Fatalf("hop provenance not decoded from rels: %#v", hop0)
	}
}

func TestTraceResourceToCodeReturnsStartWithoutPaths(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				return map[string]any{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}, nil
			},
			RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return nil, nil // no Repository paths
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code", bytes.NewBufferString(`{"start":"resource:queue"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.traceResourceToCode(rec, req)

	data := testutil.DecodeImpactEnvelopeData(t, rec)
	start, _ := data["start"].(map[string]any)
	if start["id"] != "resource:queue" || start["name"] != "queue" {
		t.Fatalf("start must be hydrated from the resolver even with no paths: %#v", data["start"])
	}
	if got, want := data["count"], float64(0); got != want {
		t.Fatalf("count = %#v, want 0", got)
	}
}

func TestExplainDependencyPathAnchorsResolvedEndpoints(t *testing.T) {
	t.Parallel()

	var resolveCyphers []string
	var pathCypher string
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "shortestPath") {
					pathCypher = cypher
					return nil, nil // no path found in this shape assertion
				}
				// A per-label CALL{UNION} resolve, one per endpoint.
				resolveCyphers = append(resolveCyphers, cypher)
				if _, ok := params["source_id"]; ok {
					return map[string]any{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}, nil
				}
				return map[string]any{"label": "Repository", "id": "repo:api", "name": "api", "labels": []any{"Repository"}}, nil
			},
		},
	}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/explain-dependency-path",
		bytes.NewBufferString(`{"source":"resource:queue","target":"repo:api"}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.explainDependencyPath(rec, req)

	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if len(resolveCyphers) != 2 {
		t.Fatalf("want two per-label resolve queries (source, target), got %d", len(resolveCyphers))
	}
	for _, q := range resolveCyphers {
		assertNoImpactLabelDisjunction(t, q)
		if !strings.Contains(q, "CALL {") {
			t.Fatalf("resolve query must be a CALL{UNION}: %s", q)
		}
	}
	assertNoImpactLabelDisjunction(t, pathCypher)
	if !strings.Contains(pathCypher, "shortestPath((source:CloudResource {id: $source_id})-[*1..8]-(target:Repository {id: $target_id}))") {
		t.Fatalf("shortestPath must anchor both resolved labels inline: %s", pathCypher)
	}
	if strings.Contains(pathCypher, "all(n IN nodes(path)") || strings.Contains(pathCypher, "IN labels(") {
		t.Fatalf("shortestPath must leave legacy-key suppression to the backend-independent Go path guard: %s", pathCypher)
	}
	// The handler intentionally returns "path": null when no path exists.
	if v, ok := data["path"]; ok && v != nil {
		t.Fatalf("path = %#v, want absent/null when no shortest path exists", v)
	}
	// Source and target are still resolved and returned.
	if src, _ := data["source"].(map[string]any); querycontract.StringVal(src, "id") != "resource:queue" {
		t.Fatalf("source = %#v, want resolved resource:queue", data["source"])
	}
}

type legacyKeyPathProbe struct {
	stubImpactPathProbe
	hopCalls int
}

func (*legacyKeyPathProbe) ResolveAnchor(_ context.Context, _ querycontract.GraphQuery, _, id string) (*deployment.ResolvedImpactAnchor, error) {
	return &deployment.ResolvedImpactAnchor{ID: id, Name: id, Label: "Workload", Labels: []string{"Workload"}}, nil
}

func (*legacyKeyPathProbe) PathHasNodes(any) bool { return true }

func (*legacyKeyPathProbe) PathNodes(any) []deployment.ImpactNodeIdentity {
	return []deployment.ImpactNodeIdentity{
		{ID: "workload:source", Labels: []string{"Workload"}},
		{ID: "legacy-key-id", Name: "legacy-key-name", Labels: []string{"CloudResource"}, ResourceType: "aws_appsync_api_key"},
		{ID: "workload:target", Labels: []string{"Workload"}},
	}
}

func (p *legacyKeyPathProbe) DependencyHops(_, _ any) []map[string]any {
	p.hopCalls++
	return []map[string]any{{"from_id": "workload:source", "to_id": "legacy-key-id", "to_name": "legacy-key-name"}}
}

func TestExplainDependencyPathSuppressesKeyWhenBackendIgnoresPathPredicate(t *testing.T) {
	t.Parallel()
	probe := &legacyKeyPathProbe{}
	handler := &Handler{
		Profile:   querycontract.ProfileLocalAuthoritative,
		PathProbe: probe,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "shortestPath") {
					return map[string]any{"depth": 2, "ns": "backend-path", "rels": "backend-relationships"}, nil
				}
				if _, ok := params["source_id"]; ok {
					return map[string]any{"label": "Workload", "id": "workload:source", "name": "source", "labels": []any{"Workload"}}, nil
				}
				return map[string]any{"label": "Workload", "id": "workload:target", "name": "target", "labels": []any{"Workload"}}, nil
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path", bytes.NewBufferString(`{"source":"workload:source","target":"workload:target"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.explainDependencyPath(rec, req)
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if path, ok := data["path"]; ok && path != nil {
		t.Fatalf("path exposed a legacy key when the backend ignored the path predicate: %#v", path)
	}
	if probe.hopCalls != 0 {
		t.Fatalf("DependencyHops calls = %d, want 0 for a path crossing a historical key", probe.hopCalls)
	}
	if source, _ := data["source"].(map[string]any); source["id"] != "workload:source" {
		t.Fatalf("source = %#v, want the resolved healthy source", data["source"])
	}
	if target, _ := data["target"].(map[string]any); target["id"] != "workload:target" {
		t.Fatalf("target = %#v, want the resolved healthy target", data["target"])
	}
}
