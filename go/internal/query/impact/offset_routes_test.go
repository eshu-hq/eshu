// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// limitedRows returns the first $limit rows of rows, the way a backend
// honors LIMIT on an ordered read.
func limitedRows(rows []map[string]any, params map[string]any) []map[string]any {
	limit, ok := params["limit"].(int)
	if !ok || limit > len(rows) {
		return rows
	}
	return rows[:limit]
}

// postImpactRouteStatus posts body to path and returns the status code and,
// on 200, the decoded data payload.
func postImpactRouteStatus(t *testing.T, handler *Handler, path, body string) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		return w.Code, nil
	}
	envelope := decodePreChangeEnvelope(t, w)
	data, _ := envelope.Data.(map[string]any)
	return w.Code, data
}

func fieldValues(t *testing.T, rows any, key string) []string {
	t.Helper()
	list, ok := rows.([]any)
	if !ok {
		t.Fatalf("rows type = %T, want []any", rows)
	}
	values := make([]string, 0, len(list))
	for _, row := range list {
		values = append(values, fmt.Sprint(row.(map[string]any)[key]))
	}
	return values
}

func assertFieldPage(t *testing.T, data map[string]any, listKey, idKey string, want []string, wantHasMore bool, wantNext any) {
	t.Helper()
	if got := fieldValues(t, data[listKey], idKey); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s.%s = %v, want %v", listKey, idKey, got, want)
	}
	assertImpactPagination(t, data, len(want), wantHasMore, wantNext)
}

// TestImpactRoutesRejectOutOfRangeOffset pins the bounded offset contract on
// every paged impact route: a negative or over-cap offset answers 400.
func TestImpactRoutesRejectOutOfRangeOffset(t *testing.T) {
	t.Parallel()

	routes := map[string]string{
		"/api/v0/impact/change-surface":             `{"target":"orders","offset":%d}`,
		"/api/v0/impact/change-surface/investigate": `{"service_name":"orders","offset":%d}`,
		"/api/v0/impact/pre-change":                 `{"service_name":"orders","offset":%d}`,
		"/api/v0/impact/developer-change-plan":      `{"service_name":"orders","offset":%d}`,
	}
	for path, body := range routes {
		for _, offset := range []int{-1, impactMaxOffset + 1} {
			handler := &Handler{Neo4j: &recordingChangeSurfaceGraph{}, Profile: querycontract.ProfileLocalAuthoritative}
			if code, _ := postImpactRouteStatus(t, handler, path, fmt.Sprintf(body, offset)); code != http.StatusBadRequest {
				t.Fatalf("%s offset=%d status = %d, want 400", path, offset, code)
			}
		}
	}
}

func legacyOffsetGraph() *recordingChangeSurfaceGraph {
	rows := make([]map[string]any, 0, 5)
	for _, suffix := range []string{"a", "b", "c", "d", "e"} {
		rows = append(rows, map[string]any{
			"id": "repo:" + suffix, "name": "r" + suffix, "labels": []any{"Repository"}, "depth": int64(1),
			"rels": []any{map[string]any{"type": "DEFINES", "properties": map[string]any{}}},
		})
	}
	return &recordingChangeSurfaceGraph{runFunc: func(cypher string, params map[string]any) ([]map[string]any, error) {
		if strings.Contains(cypher, "MATCH (n:Workload {id:") {
			return []map[string]any{{"id": "workload:orders", "name": "orders", "labels": []any{"Workload"}}}, nil
		}
		if strings.Contains(cypher, "relationships(path)") && strings.Contains(cypher, "*1..1]") {
			return limitedRows(rows, params), nil
		}
		return nil, nil
	}}
}

func TestFindChangeSurfaceAppliesOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/change-surface"
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: legacyOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"kind":"service","target":"orders","limit":2,"offset":2}`)
	assertFieldPage(t, data, "impacted", "id", []string{"repo:c", "repo:d"}, true, 4)
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: legacyOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"kind":"service","target":"orders","limit":2,"offset":4}`)
	assertFieldPage(t, last, "impacted", "id", []string{"repo:e"}, false, nil)
}

func blastRadiusOffsetGraph(limits *[]any) graph.FakeGraphReader {
	rows := []map[string]any{
		{"repo": "a", "repo_id": "repo-a", "hops": int64(1)},
		{"repo": "b", "repo_id": "repo-b", "hops": int64(1)},
		{"repo": "c", "repo_id": "repo-c", "hops": int64(2)},
		{"repo": "d", "repo_id": "repo-d", "hops": int64(2)},
		{"repo": "e", "repo_id": "repo-e", "hops": int64(3)},
	}
	return graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "SATISFIED_BY"), strings.Contains(cypher, "PROVISIONS_DEPENDENCY_FOR*1..5"):
			return nil, nil
		case strings.Contains(cypher, "CORRELATES_DEPLOYABLE_UNIT|DEPLOYS_FROM*1..5"):
			*limits = append(*limits, params["limit"])
			return limitedRows(rows, params), nil
		default:
			return nil, nil
		}
	}}
}

func TestFindBlastRadiusAppliesOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/blast-radius"
	var limits []any
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: blastRadiusOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"target":"payments-core","target_type":"repository","limit":2,"offset":2}`)
	assertFieldPage(t, data, "affected", "repo_id", []string{"repo-c", "repo-d"}, true, 4)
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if len(limits) != 1 || limits[0] != 5 {
		t.Fatalf("affected read limits = %v, want [offset+limit+1 = 5]", limits)
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: blastRadiusOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"target":"payments-core","target_type":"repository","limit":2,"offset":4}`)
	assertFieldPage(t, last, "affected", "repo_id", []string{"repo-e"}, false, nil)

	if code, _ := postImpactRouteStatus(t, &Handler{Neo4j: blastRadiusOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"target":"payments-core","target_type":"repository","offset":-1}`); code != http.StatusBadRequest {
		t.Fatalf("negative offset status = %d, want 400", code)
	}
}

// skipLimitedRows applies $offset then $limit, the way a backend honors
// SKIP/LIMIT on an ordered read.
func skipLimitedRows(rows []map[string]any, params map[string]any) []map[string]any {
	offset, _ := params["offset"].(int)
	if offset >= len(rows) {
		return nil
	}
	return limitedRows(rows[offset:], params)
}

func contractOffsetGraph() *recordingChangeSurfaceGraph {
	rows := make([]map[string]any, 0, 5)
	for _, suffix := range []string{"a", "b", "c", "d", "e"} {
		rows = append(rows, map[string]any{
			"endpoint_id": "endpoint:" + suffix, "provider_repo_id": "repo-api", "provider_repo": "api",
			"path": "/" + suffix, "methods": []any{"get"},
		})
	}
	return &recordingChangeSurfaceGraph{runFunc: func(_ string, params map[string]any) ([]map[string]any, error) {
		return skipLimitedRows(rows, params), nil
	}}
}

func TestContractImpactAppliesOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/contracts"
	graph := contractOffsetGraph()
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"family":"http","provider_repo_id":"repo-api","limit":2,"offset":2}`)
	assertFieldPage(t, data, "providers", "route", []string{"/c", "/d"}, true, 4)
	call := graph.runCalls[0]
	if !strings.Contains(call.cypher, "SKIP $offset") || call.params["offset"] != 2 || call.params["limit"] != 3 {
		t.Fatalf("contract read = %q params=%v, want SKIP $offset with offset=2 limit=3", call.cypher, call.params)
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: contractOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"family":"http","provider_repo_id":"repo-api","limit":2,"offset":4}`)
	assertFieldPage(t, last, "providers", "route", []string{"/e"}, false, nil)

	if code, _ := postImpactRouteStatus(t, &Handler{Neo4j: contractOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"family":"http","provider_repo_id":"repo-api","offset":10001}`); code != http.StatusBadRequest {
		t.Fatalf("over-cap offset status = %d, want 400", code)
	}
}

func entityMapOffsetGraph() *recordingChangeSurfaceGraph {
	neighbors := func(prefix string, suffixes ...string) []map[string]any {
		rows := make([]map[string]any, 0, len(suffixes))
		for _, suffix := range suffixes {
			rows = append(rows, map[string]any{
				"id": prefix + suffix, "name": prefix + suffix, "entity_labels": []any{"Workload"}, "relationship_type": "DEPENDS_ON",
			})
		}
		return rows
	}
	incoming := neighbors("in-", "a", "b")
	outgoing := neighbors("out-", "a", "b", "c")
	return &recordingChangeSurfaceGraph{runFunc: func(cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case !strings.Contains(cypher, "$from_id"):
			return []map[string]any{{
				"id": "workload:orders", "name": "orders", "labels": []any{"Workload"},
				"anchor_label": "Workload", "anchor_property": "id", "anchor_value": "workload:orders",
			}}, nil
		case strings.Contains(cypher, "<-[rel:"):
			return limitedRows(incoming, params), nil
		default:
			return limitedRows(outgoing, params), nil
		}
	}}
}

// TestEntityMapAppliesOffset pages the merged neighborhood in its response
// order (incoming before outgoing): offset 2 skips both incoming rows.
func TestEntityMapAppliesOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/entity-map"
	graph := entityMapOffsetGraph()
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"from":"workload:orders","from_type":"workload","limit":2,"offset":2}`)
	evidence := data["evidence"].(map[string]any)
	if got := fieldValues(t, evidence["relationships"], "entity_id"); strings.Join(got, ",") != "out-a,out-b" {
		t.Fatalf("relationships = %v, want [out-a out-b]", got)
	}
	assertImpactPagination(t, data, 2, true, 4)
	for _, call := range graph.runCalls {
		if strings.Contains(call.cypher, "$from_id") && call.params["limit"] != 5 {
			t.Fatalf("traversal limit = %#v, want offset+limit+1 = 5", call.params["limit"])
		}
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: entityMapOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"from":"workload:orders","from_type":"workload","limit":2,"offset":4}`)
	if got := fieldValues(t, last["evidence"].(map[string]any)["relationships"], "entity_id"); strings.Join(got, ",") != "out-c" {
		t.Fatalf("last page relationships = %v, want [out-c]", got)
	}
	assertImpactPagination(t, last, 1, false, nil)
}

func traceToCodeOffsetGraph(limits *[]any) graph.FakeGraphReaderWithSingle {
	rows := make([]map[string]any, 0, 5)
	for i, suffix := range []string{"a", "b", "c", "d", "e"} {
		rows = append(rows, map[string]any{"repo_id": "repo-" + suffix, "repo_name": suffix, "depth": int64(i + 1), "rels": []any{}})
	}
	return graph.FakeGraphReaderWithSingle{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		if strings.Contains(cypher, "AS label,") {
			return []map[string]any{{"label": "CloudResource", "id": "resource:queue", "name": "queue", "labels": []any{"CloudResource"}}}, nil
		}
		if !strings.Contains(cypher, "MATCH path =") || !strings.Contains(cypher, "(repo:Repository)") {
			return nil, nil
		}
		*limits = append(*limits, params["limit"])
		return limitedRows(rows, params), nil
	}}
}

func TestTraceResourceToCodeAppliesOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/trace-resource-to-code"
	var limits []any
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: traceToCodeOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"start":"resource:queue","limit":2,"offset":2}`)
	assertFieldPage(t, data, "paths", "repo_id", []string{"repo-c", "repo-d"}, true, 4)
	if len(limits) == 0 || limits[0] != 5 {
		t.Fatalf("traversal limits = %v, want first read offset+limit+1 = 5", limits)
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: traceToCodeOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"start":"resource:queue","limit":2,"offset":4}`)
	assertFieldPage(t, last, "paths", "repo_id", []string{"repo-e"}, false, nil)

	if code, _ := postImpactRouteStatus(t, &Handler{Neo4j: traceToCodeOffsetGraph(&limits), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"start":"resource:queue","offset":-3}`); code != http.StatusBadRequest {
		t.Fatalf("negative offset status = %d, want 400", code)
	}
}

// TestDeploymentConfigInfluenceAppliesSectionOffset pins the sectioned page:
// offset and limit apply to every section list, has_more reports whether any
// section has rows past the page, and the continuation advances by limit.
func TestDeploymentConfigInfluenceAppliesSectionOffset(t *testing.T) {
	t.Parallel()

	workload := func() map[string]any {
		return map[string]any{
			"id": "workload:payments-api", "name": "payments-api",
			"image_refs":               []any{"img:e", "img:d", "img:c", "img:b", "img:a"},
			"deployment_source_limits": deploymentConfigExactDeploymentSourceLimits(),
			"k8s_resource_limits":      deploymentConfigExactK8sResourceLimits(),
		}
	}
	page := buildDeploymentConfigInfluenceResponse(deploymentConfigInfluenceRequest{ServiceName: "payments-api", Limit: 2, Offset: 2}, workload())
	assertTypedFieldPage(t, page, "image_tag_sources", "image_ref", []string{"img:c", "img:d"})
	assertTypedPagination(t, page, 2, true, 4)

	last := buildDeploymentConfigInfluenceResponse(deploymentConfigInfluenceRequest{ServiceName: "payments-api", Limit: 2, Offset: 4}, workload())
	assertTypedFieldPage(t, last, "image_tag_sources", "image_ref", []string{"img:e"})
	assertTypedPagination(t, last, 1, false, nil)

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	if code, _ := postImpactRouteStatus(t, handler, "/api/v0/impact/deployment-config-influence", `{"service_name":"payments-api","offset":-1}`); code != http.StatusBadRequest {
		t.Fatalf("negative offset status = %d, want 400", code)
	}
}

func assertTypedFieldPage(t *testing.T, resp map[string]any, listKey, key string, want []string) {
	t.Helper()
	got := make([]string, 0)
	for _, row := range querycontract.MapSliceValue(resp, listKey) {
		got = append(got, querycontract.StringVal(row, key))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s.%s = %v, want %v", listKey, key, got, want)
	}
}

func assertTypedPagination(t *testing.T, resp map[string]any, wantReturned int, wantHasMore bool, wantNext any) {
	t.Helper()
	if got := resp["next_offset"]; fmt.Sprint(got) != fmt.Sprint(wantNext) {
		t.Fatalf("next_offset = %#v, want %#v", got, wantNext)
	}
	page, ok := resp["pagination"].(pagination.Metadata)
	if !ok {
		t.Fatalf("pagination = %#v, want pagination.Metadata", resp["pagination"])
	}
	if page.Returned != wantReturned || page.HasMore != wantHasMore || page.Mode != pagination.ModeOffset {
		t.Fatalf("pagination = %+v, want returned=%d has_more=%v mode=offset", page, wantReturned, wantHasMore)
	}
	if wantHasMore && fmt.Sprint(page.NextArgs["offset"]) != fmt.Sprint(wantNext) {
		t.Fatalf("pagination.next_args = %#v, want offset %v", page.NextArgs, wantNext)
	}
}

func resourceInvestigationOffsetGraph() *recordingResourceInvestigationGraph {
	incoming := make([]map[string]any, 0, 5)
	for i, suffix := range []string{"a", "b", "c", "d", "e"} {
		incoming = append(incoming, map[string]any{
			"repo_id": "repo-" + suffix, "repo_name": suffix, "direction": "incoming", "depth": int64(i + 1),
			"hops": []any{map[string]any{"type": "PROVISIONS", "reason": "terraform"}},
		})
	}
	return &recordingResourceInvestigationGraph{
		runRows: [][]map[string]any{{{
			"id": "cloud:rds:orders", "name": "orders-db", "labels": []any{"CloudResource"},
			"resource_type": "aws_db_instance", "provider": "aws", "environment": "prod", "repo_id": "repo-infra",
		}}},
		incomingRows: incoming,
	}
}

// TestInvestigateResourceAppliesSectionOffset pins the sectioned page over the
// workload and provisioning-path sections: each section reads offset+limit
// rows, the page skips offset per section, and continuation advances by limit.
func TestInvestigateResourceAppliesSectionOffset(t *testing.T) {
	t.Parallel()

	path := "/api/v0/impact/resource-investigation"
	_, data := postImpactRouteStatus(t, &Handler{Neo4j: resourceInvestigationOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"query":"orders-db","limit":2,"offset":2}`)
	assertFieldPage(t, data, "provisioning_paths", "repo_id", []string{"repo-c", "repo-d"}, true, 4)
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}

	_, last := postImpactRouteStatus(t, &Handler{Neo4j: resourceInvestigationOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"query":"orders-db","limit":2,"offset":4}`)
	assertFieldPage(t, last, "provisioning_paths", "repo_id", []string{"repo-e"}, false, nil)

	if code, _ := postImpactRouteStatus(t, &Handler{Neo4j: resourceInvestigationOffsetGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path,
		`{"query":"orders-db","offset":10001}`); code != http.StatusBadRequest {
		t.Fatalf("over-cap offset status = %d, want 400", code)
	}
}

// TestImpactPaginationStopsAtMaxOffset proves a continuation never names an
// offset the route would reject: a page ending past impactMaxOffset still
// reports has_more but carries no next_offset or next_args, while a page
// ending exactly at the cap keeps its continuation.
func TestImpactPaginationStopsAtMaxOffset(t *testing.T) {
	t.Parallel()

	past := map[string]any{}
	attachImpactPagination(past, 100, 100, impactMaxOffset-10, true)
	if got := past["next_offset"]; got != nil {
		t.Fatalf("next_offset past the cap = %v, want nil", got)
	}
	meta, ok := past["pagination"].(pagination.Metadata)
	if !ok {
		t.Fatalf("pagination type = %T, want pagination.Metadata", past["pagination"])
	}
	if !meta.HasMore || meta.NextArgs != nil {
		t.Fatalf("pagination past the cap = has_more %v next_args %v, want has_more true and no next_args", meta.HasMore, meta.NextArgs)
	}

	atCap := map[string]any{}
	attachImpactPagination(atCap, 100, 100, impactMaxOffset-100, true)
	if got := atCap["next_offset"]; got != impactMaxOffset {
		t.Fatalf("next_offset at the cap = %v, want %d", got, impactMaxOffset)
	}
}
