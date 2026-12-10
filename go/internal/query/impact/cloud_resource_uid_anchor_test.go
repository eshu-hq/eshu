// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// The #12428 tests below pin the CloudResource uid anchor. CloudResource.uid
// carries the cloud_resource_uid_unique constraint; CloudResource.id has no
// index, and `coalesce(resource.id, resource.uid, ...) = $resource_id` defeats
// every index. Both shapes let Neo4j seed the variable-length traversal from
// the Repository side and filter the resource last (1.7M db hits for the
// investigate read and 93M for the scoped trace on a seeded 30k-resource
// graph). A CloudResource that carries a uid anchors on it instead.

const uidAnchorTestUID = "aws:ec2:instance:i-0abc"

func TestTraceResourceToCodeAnchorsCloudResourceOnUID(t *testing.T) {
	t.Parallel()

	var gotCypher string
	var gotParams map[string]any
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS label,") {
					return []map[string]any{{
						"label": "CloudResource", "id": uidAnchorTestUID, "uid": uidAnchorTestUID,
						"name": "eks-node", "labels": []any{"CloudResource"},
					}}, nil
				}
				if strings.HasPrefix(cypher, "MATCH path =") {
					gotCypher, gotParams = cypher, params
				}
				return nil, nil
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code",
		bytes.NewBufferString(`{"start":"eks-node","max_depth":4}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.traceResourceToCode(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(gotCypher, "MATCH path = (start:CloudResource {uid: $start_id})-[*1..4]->(repo:Repository)") {
		t.Fatalf("trace traversal must anchor on the CloudResource uid unique index:\n%s", gotCypher)
	}
	if got := gotParams["start_id"]; got != uidAnchorTestUID {
		t.Fatalf("params[start_id] = %#v, want resolved uid %q", got, uidAnchorTestUID)
	}
}

// traceCypherCapture wraps the #5167 two-tenant fixture and records every
// resource-to-code traversal statement with its params.
type traceCypherCapture struct {
	*twoTenantGraph
	mu      sync.Mutex
	cyphers []string
	params  []map[string]any
}

func (c *traceCypherCapture) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if strings.HasPrefix(cypher, "MATCH path =") && strings.Contains(cypher, "(repo:Repository)") {
		c.mu.Lock()
		c.cyphers = append(c.cyphers, cypher)
		c.params = append(c.params, params)
		c.mu.Unlock()
	}
	return c.twoTenantGraph.Run(ctx, cypher, params)
}

func (c *traceCypherCapture) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := c.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// TestScopedTraceResourceToCodeAnchorsCloudResourceOnUID pins the shape behind
// the measured regression: with the grant bound on the terminal Repository,
// an unindexed `{id: $start_id}` start let Neo4j seed the walk from the
// granted repositories (93M db hits). The scoped statement must anchor the
// start on the uid unique constraint and still return only granted paths.
func TestScopedTraceResourceToCodeAnchorsCloudResourceOnUID(t *testing.T) {
	t.Parallel()

	a := tenantAAuth()
	capture := &traceCypherCapture{twoTenantGraph: &twoTenantGraph{tracePaths: traceFixturePaths()}}
	handler := &Handler{Neo4j: capture, Profile: querycontract.ProfileLocalAuthoritative}
	rec := postImpact(t, handler, traceRoute, `{"start":"bucket-shared"}`, &a)

	if len(capture.cyphers) != 1 {
		t.Fatalf("traversal statements = %d, want 1; body = %s", len(capture.cyphers), rec.Body.String())
	}
	cypher, params := capture.cyphers[0], capture.params[0]
	wantHead := "MATCH path = (start:CloudResource {uid: $start_id})-[*1..8]->(repo:Repository)\nWHERE (repo.id IN $allowed_repository_ids OR repo.id IN $allowed_scope_ids)"
	if !strings.HasPrefix(cypher, wantHead) {
		t.Fatalf("scoped traversal must anchor on the CloudResource uid with the grant on the terminal:\n%s", cypher)
	}
	if got := params["start_id"]; got != "cr-shared" {
		t.Fatalf("params[start_id] = %#v, want resolved uid cr-shared", got)
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if got := traceRepoIDs(t, data); !slices.Equal(got, []string{"repo-a"}) {
		t.Fatalf("repo ids = %v, want [repo-a]", got)
	}
	assertNoTenantB(t, rec.Body.String())
}

func TestExplainDependencyPathBindsCloudResourceUID(t *testing.T) {
	t.Parallel()

	var pathCypher string
	var pathParams map[string]any
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunSingleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "shortestPath") {
					pathCypher, pathParams = cypher, params
					return nil, nil
				}
				if _, ok := params["source_id"]; ok {
					return map[string]any{
						"label": "CloudResource", "id": "legacy-id", "uid": uidAnchorTestUID,
						"name": "eks-node", "labels": []any{"CloudResource"},
					}, nil
				}
				return map[string]any{"label": "Repository", "id": "repo:api", "name": "api", "labels": []any{"Repository"}}, nil
			},
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/explain-dependency-path",
		bytes.NewBufferString(`{"source":"eks-node","target":"repo:api"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.explainDependencyPath(rec, req)

	if !strings.Contains(pathCypher, "shortestPath((source:CloudResource {uid: $source_id})-[*1..8]-(target:Repository {id: $target_id}))") {
		t.Fatalf("shortestPath must anchor the CloudResource source on uid: %s", pathCypher)
	}
	if got := pathParams["source_id"]; got != uidAnchorTestUID {
		t.Fatalf("params[source_id] = %#v, want resolved uid %q", got, uidAnchorTestUID)
	}
	if got := pathParams["target_id"]; got != "repo:api" {
		t.Fatalf("params[target_id] = %#v, want repo:api", got)
	}
}

func TestResourceInvestigationReadsAnchorCloudResourceOnUID(t *testing.T) {
	t.Parallel()

	req := ResourceInvestigationRequest{MaxDepth: 4, Limit: 25}
	tests := []struct {
		name       string
		selected   *ResourceInvestigationCandidate
		wantAnchor string
		wantUID    bool
	}{
		{
			name:       "uid without arn",
			selected:   &ResourceInvestigationCandidate{ID: uidAnchorTestUID, UID: uidAnchorTestUID, Labels: []string{"CloudResource"}},
			wantAnchor: "resource.uid = $resource_uid",
			wantUID:    true,
		},
		{
			name: "uid with arn keeps the arn widening",
			selected: &ResourceInvestigationCandidate{
				ID: uidAnchorTestUID, UID: uidAnchorTestUID, Labels: []string{"CloudResource"},
				Arn: "arn:aws:ec2:us-east-1:111:instance/i-0abc",
			},
			wantAnchor: "resource.uid = $resource_uid OR resource.arn = $resource_arn",
			wantUID:    true,
		},
		{
			name:       "cloud resource without uid keeps the legacy anchor",
			selected:   &ResourceInvestigationCandidate{ID: "ri5287:res", Labels: []string{"CloudResource"}},
			wantAnchor: "coalesce(resource.id, resource.uid, resource.resource_id, resource.name) = $resource_id",
		},
		{
			name:       "non-cloud label keeps the legacy anchor",
			selected:   &ResourceInvestigationCandidate{ID: "k8s:svc", UID: "k8s:svc", Labels: []string{"K8sResource"}},
			wantAnchor: "coalesce(resource.id, resource.uid, resource.resource_id, resource.name) = $resource_id",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reads := map[string]string{
				"outgoing":  ResourceInvestigationRepoPathsCypher(req, tc.selected, "outgoing"),
				"incoming":  ResourceInvestigationRepoPathsCypher(req, tc.selected, "incoming"),
				"workloads": ResourceInvestigationWorkloadsCypher(tc.selected),
			}
			for name, cypher := range reads {
				if !strings.Contains(cypher, tc.wantAnchor) {
					t.Fatalf("%s read missing anchor %q:\n%s", name, tc.wantAnchor, cypher)
				}
				if tc.wantUID && strings.Contains(cypher, "coalesce(resource.id") {
					t.Fatalf("%s read must not filter the resource through coalesce:\n%s", name, cypher)
				}
			}
			params := ResourceInvestigationAnchorParams(tc.selected, nil)
			if got := params["resource_id"]; got != tc.selected.ID {
				t.Fatalf("params[resource_id] = %#v, want %q", got, tc.selected.ID)
			}
			uid, hasUID := params["resource_uid"]
			if hasUID != tc.wantUID {
				t.Fatalf("params has resource_uid = %v, want %v (%v)", hasUID, tc.wantUID, params)
			}
			if tc.wantUID && uid != tc.selected.UID {
				t.Fatalf("params[resource_uid] = %#v, want %q", uid, tc.selected.UID)
			}
		})
	}
}

func TestResourceInvestigationSelectorCarriesUID(t *testing.T) {
	t.Parallel()

	cypher := ResourceInvestigationSelectorLabelCypher(
		ResourceInvestigationRequest{Query: "i-0abc", Limit: 25},
		querycontract.RepositoryAccessFilter{AllScopes: true},
		"CloudResource",
		ResourceInvestigationExactSelectorPredicates,
	)
	if !strings.Contains(cypher, "coalesce(n.uid, '') AS uid") {
		t.Fatalf("selector must return the node uid for the indexed traversal anchor:\n%s", cypher)
	}
	candidates := resourceInvestigationCandidates([]map[string]any{
		{"id": uidAnchorTestUID, "uid": uidAnchorTestUID, "name": "eks-node", "labels": []any{"CloudResource"}},
	})
	if len(candidates) != 1 || candidates[0].UID != uidAnchorTestUID {
		t.Fatalf("candidates = %#v, want one candidate carrying uid %q", candidates, uidAnchorTestUID)
	}
	if _, exposed := candidates[0].Map()["uid"]; exposed {
		t.Fatalf("candidate map must keep its response shape; uid is an internal anchor key: %#v", candidates[0].Map())
	}
}

func TestTraceResourceToCodeAnchorsContainerImageOnUIDAndFiltersScopedGrants(t *testing.T) {
	t.Parallel()

	var gotCypher string
	var gotParams map[string]any
	handler := &Handler{
		Profile: querycontract.ProfileLocalAuthoritative,
		Neo4j: graph.FakeGraphReaderWithSingle{
			RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "AS label,"):
					return []map[string]any{
						{"label": "ContainerImage", "id": "oci:manifest:sha256:foreign", "uid": "oci:manifest:sha256:foreign", "name": "sha256:shared", "labels": []any{"ContainerImage"}},
						{"label": "ContainerImage", "id": "oci:manifest:sha256:granted", "uid": "oci:manifest:sha256:granted", "name": "sha256:shared", "labels": []any{"ContainerImage"}},
					}, nil
				case strings.Contains(cypher, "MATCH (img:ContainerImage {uid: u})"):
					return []map[string]any{
						{"uid": "oci:manifest:sha256:foreign", "repo_id": "repo-b"},
						{"uid": "oci:manifest:sha256:granted", "repo_id": "repo-a"},
					}, nil
				case strings.HasPrefix(cypher, "MATCH path ="):
					gotCypher, gotParams = cypher, params
					return []map[string]any{{
						"repo_id":   "repo-a",
						"repo_name": "svc-a",
						"depth":     int64(1),
						"ns": []any{
							map[string]any{"properties": map[string]any{"id": "oci:manifest:sha256:granted", "uid": "oci:manifest:sha256:granted", "name": "sha256:shared"}, "labels": []any{"ContainerImage"}},
							map[string]any{"properties": map[string]any{"id": "repo-a", "name": "svc-a"}, "labels": []any{"Repository"}},
						},
						"rels": []any{
							map[string]any{"type": "BUILT_FROM", "properties": map[string]any{"confidence": 1.0, "reason": "oci_provenance"}},
						},
					}}, nil
				default:
					return nil, nil
				}
			},
		},
	}

	a := tenantAAuth()
	rec := postImpact(t, handler, traceRoute, `{"start":"sha256:shared","max_depth":4}`, &a)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (ungranted image filtered before ambiguity); body = %s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(gotCypher, "MATCH path = (start:ContainerImage {uid: $start_id})-[*1..4]->(repo:Repository)") {
		t.Fatalf("traversal must anchor ContainerImage on uid unique index:\n%s", gotCypher)
	}
	if got := gotParams["start_id"]; got != "oci:manifest:sha256:granted" {
		t.Fatalf("params[start_id] = %#v, want oci:manifest:sha256:granted", got)
	}
	data := testutil.DecodeImpactEnvelopeData(t, rec)
	if got := traceRepoIDs(t, data); !slices.Equal(got, []string{"repo-a"}) {
		t.Fatalf("repo ids = %v, want [repo-a]", got)
	}
	assertNoTenantB(t, rec.Body.String())
}

func TestResourceInvestigationRepoPathsFencesDerivedOwnedBy(t *testing.T) {
	t.Parallel()

	req := ResourceInvestigationRequest{MaxDepth: 4, Limit: 25}
	selected := &ResourceInvestigationCandidate{
		ID:     uidAnchorTestUID,
		UID:    uidAnchorTestUID,
		Arn:    "arn:aws:ecr:us-east-1:123456789012:repository/team/api",
		Labels: []string{"CloudResource"},
	}

	for _, direction := range []string{"outgoing", "incoming"} {
		cypher := ResourceInvestigationRepoPathsCypher(req, selected, direction)
		wantFence := "AND NONE(r IN rels WHERE type(r) = 'DERIVED_OWNED_BY' OR coalesce(r.source_confidence, '') = 'derived')"
		if !strings.Contains(cypher, wantFence) {
			t.Fatalf("direction=%s: ResourceInvestigationRepoPathsCypher missing derived fence %q:\n%s", direction, wantFence, cypher)
		}
		if !strings.Contains(cypher, "WHERE (resource.uid = $resource_uid OR resource.arn = $resource_arn)") {
			t.Fatalf("direction=%s: anchor disjunction must be parenthesized before AND NONE fence:\n%s", direction, cypher)
		}
	}
}
