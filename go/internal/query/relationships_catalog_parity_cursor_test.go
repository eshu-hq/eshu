// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type parityEdgeFixture struct {
	verb          string
	sourceLabel   string
	sourceID      string
	sourceName    string
	sourceKey     string
	sourceRepo    string // repo_id / Repository.id / MATCHES_STATE owning repo
	sourceMatched bool   // for TerraformStateResource MATCHES_STATE provenance
	targetID      string
	targetName    string
	targetKey     string
	targetRepo    string
	evidence      string
	sourceTool    string
}

type parityEdgesGraphReader struct {
	mu    sync.Mutex
	edges []parityEdgeFixture
	calls []struct {
		cypher string
		params map[string]any
	}
}

func (f *parityEdgesGraphReader) RunSingle(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
	verb := verbInCypher(cypher)
	count := 0
	for _, e := range f.edges {
		if e.verb == verb {
			count++
		}
	}
	return map[string]any{"count": int64(count)}, nil
}

func (f *parityEdgesGraphReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, struct {
		cypher string
		params map[string]any
	}{cypher, params})
	f.mu.Unlock()
	if strings.Contains(cypher, "source_tool IS NOT NULL") {
		return nil, nil
	}
	verb := verbInCypher(cypher)
	limit, _ := params["limit"].(int)
	toolFilter, _ := params["source_tool"].(string)
	cursorSource, _ := params["cursor_source"].(string)
	cursorTarget, _ := params["cursor_target"].(string)
	granted := scopedEdgeGrantSet(params)

	branches := strings.Split(cypher, "\nUNION ALL\n")
	var out []parityEdgeFixture
	for _, branch := range branches {
		label := branchSourceLabel(branch, verb)
		if label == "" {
			continue
		}
		bindsSource := strings.Contains(branch, "s.repo_id IN $allowed_repository_ids")
		bindsTarget := strings.Contains(branch, "t.repo_id IN $allowed_repository_ids")
		hasCursor := strings.Contains(branch, "$cursor_source")
		hasTool := strings.Contains(branch, "r.source_tool = $source_tool")

		var matched []parityEdgeFixture
		for _, e := range f.edges {
			if e.verb != verb || e.sourceLabel != label {
				continue
			}
			if hasTool && e.sourceTool != toolFilter {
				continue
			}
			if bindsSource && !fixtureEndpointAllowed(e.sourceLabel, e.sourceRepo, e.sourceMatched, granted) {
				continue
			}
			if bindsTarget {
				if _, ok := granted[e.targetRepo]; !ok {
					continue
				}
			}
			if hasCursor {
				if e.sourceKey < cursorSource || (e.sourceKey == cursorSource && e.targetKey <= cursorTarget) {
					continue
				}
			}
			matched = append(matched, e)
		}
		slices.SortFunc(matched, compareParityFixture)
		if limit > 0 && len(matched) > limit {
			matched = matched[:limit]
		}
		out = append(out, matched...)
	}
	slices.SortFunc(out, compareParityFixture)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	rows := make([]map[string]any, 0, len(out))
	for _, e := range out {
		rows = append(rows, map[string]any{
			"source_label": e.sourceLabel, "cursor_source_key": e.sourceKey, "cursor_target_key": e.targetKey,
			"source_id": e.sourceID, "source_name": e.sourceName, "target_id": e.targetID,
			"target_name": e.targetName, "evidence": e.evidence, "source_tool": e.sourceTool,
		})
	}
	return rows, nil
}

func branchSourceLabel(branch, verb string) string {
	marker := ")-[r:" + verb + "]"
	idx := strings.Index(branch, marker)
	if idx < 0 {
		return ""
	}
	prefix := branch[:idx]
	start := strings.LastIndex(prefix, "(s:")
	if start < 0 {
		return ""
	}
	return prefix[start+len("(s:"):]
}

func fixtureEndpointAllowed(label, repo string, matched bool, granted map[string]struct{}) bool {
	if label == "TerraformStateResource" && !matched {
		return false
	}
	_, ok := granted[repo]
	return ok
}

func compareParityFixture(a, b parityEdgeFixture) int {
	if c := strings.Compare(a.sourceLabel, b.sourceLabel); c != 0 {
		return c
	}
	if c := strings.Compare(a.sourceKey, b.sourceKey); c != 0 {
		return c
	}
	return strings.Compare(a.targetKey, b.targetKey)
}

func postRelationshipEdges(t *testing.T, handler *InfraHandler, payload map[string]any, auth *AuthContext) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
	req.Header.Set("Accept", EnvelopeMIMEType)
	if auth != nil {
		req = req.WithContext(ContextWithAuthContext(req.Context(), *auth))
	}
	rec := httptest.NewRecorder()
	handler.getRelationshipEdges(rec, req)
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec.Code, decoded
}

func envelopeData(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("response missing data object: %#v", body)
	}
	return data
}

func TestDependsOnReturnsRepositoryAndWorkloadEdgesWithGrantIsolation(t *testing.T) {
	t.Parallel()

	fixtures := []parityEdgeFixture{
		{
			verb: "DEPENDS_ON", sourceLabel: "Repository",
			sourceID: "repo:tenant-a-app", sourceName: "tenant-a-app", sourceKey: "repo:tenant-a-app", sourceRepo: "repo:tenant-a-app",
			targetID: "repo:tenant-a-lib", targetName: "tenant-a-lib", targetKey: "repo:tenant-a-lib", targetRepo: "repo:tenant-a-lib",
			evidence: "crossplane package dependsOn", sourceTool: "crossplane",
		},
		{
			verb: "DEPENDS_ON", sourceLabel: "Repository",
			sourceID: "repo:tenant-a-app", sourceName: "tenant-a-app", sourceKey: "repo:tenant-a-app", sourceRepo: "repo:tenant-a-app",
			targetID: "repo:tenant-b-secret", targetName: "tenant-b-secret", targetKey: "repo:tenant-b-secret", targetRepo: "repo:tenant-b-secret",
			evidence: "cross-tenant leak candidate", sourceTool: "crossplane",
		},
		{
			verb: "DEPENDS_ON", sourceLabel: "Workload",
			sourceID: "workload:tenant-a-api", sourceName: "tenant-a-api", sourceKey: "workload:tenant-a-api", sourceRepo: "repo:tenant-a-app",
			targetID: "workload:tenant-a-db", targetName: "tenant-a-db", targetKey: "workload:tenant-a-db", targetRepo: "repo:tenant-a-lib",
			evidence: "runtime service call",
		},
	}
	reader := &parityEdgesGraphReader{edges: fixtures}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

	// Unscoped returns both Repository and Workload edges in sorted source_label order.
	code, body := postRelationshipEdges(t, handler, map[string]any{"verb": "DEPENDS_ON"}, nil)
	if code != http.StatusOK {
		t.Fatalf("unscoped status = %d, want 200: %#v", code, body)
	}
	edges := envelopeData(t, body)["edges"].([]any)
	if len(edges) != 3 {
		t.Fatalf("unscoped DEPENDS_ON edges = %d, want 3 (2 Repository + 1 Workload)", len(edges))
	}
	if first := edges[0].(map[string]any); first["source_id"] != "repo:tenant-a-app" {
		t.Fatalf("first edge source_id = %v, want Repository edge first", first["source_id"])
	}

	// source_tool filter returns repository-level DEPENDS_ON edges stamped with crossplane.
	code, body = postRelationshipEdges(t, handler, map[string]any{"verb": "DEPENDS_ON", "source_tool": "crossplane"}, nil)
	if code != http.StatusOK {
		t.Fatalf("filtered status = %d, want 200", code)
	}
	edges = envelopeData(t, body)["edges"].([]any)
	if len(edges) != 2 {
		t.Fatalf("filtered DEPENDS_ON edges = %d, want 2 crossplane Repository edges", len(edges))
	}

	// Scoped tenant-a sees its own Repository + Workload edges and never tenant-b's target.
	tenantA := &AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		AllowedRepositoryIDs: []string{"repo:tenant-a-app", "repo:tenant-a-lib"},
	}
	code, body = postRelationshipEdges(t, handler, map[string]any{"verb": "DEPENDS_ON"}, tenantA)
	if code != http.StatusOK {
		t.Fatalf("scoped status = %d, want 200", code)
	}
	edges = envelopeData(t, body)["edges"].([]any)
	if len(edges) != 2 {
		t.Fatalf("scoped tenant-a DEPENDS_ON edges = %d, want 2 (1 Repository + 1 Workload)", len(edges))
	}
	raw, _ := json.Marshal(edges)
	if strings.Contains(string(raw), "tenant-b-secret") {
		t.Fatalf("scoped DEPENDS_ON leaked tenant-b target: %s", raw)
	}
}

func TestSatisfiedByAndReadsRemoteStateCatalogParityAndGrantIsolation(t *testing.T) {
	t.Parallel()

	fixtures := []parityEdgeFixture{
		{verb: "SATISFIED_BY", sourceLabel: "K8sResource", sourceID: "claim-a", sourceName: "db-claim", sourceKey: "claim-a", sourceRepo: "repo:tenant-a", targetID: "xrd-a", targetName: "xdatabases.platform.example", targetKey: "xrd-a", targetRepo: "repo:tenant-a-platform"},
		{verb: "SATISFIED_BY", sourceLabel: "K8sResource", sourceID: "claim-a-cross", sourceName: "cross-claim", sourceKey: "claim-a-cross", sourceRepo: "repo:tenant-a", targetID: "xrd-b", targetName: "xsecret.tenantb.example", targetKey: "xrd-b", targetRepo: "repo:tenant-b"},
		{verb: "READS_REMOTE_STATE", sourceLabel: "TerraformStateResource", sourceID: "tfstate-a", sourceName: "data.terraform_remote_state.net", sourceKey: "tfstate-a", sourceRepo: "repo:tenant-a", sourceMatched: true, targetID: "backend-a", targetName: "s3://net-state", targetKey: "backend-a", targetRepo: "repo:tenant-a-platform"},
		{verb: "READS_REMOTE_STATE", sourceLabel: "TerraformStateResource", sourceID: "tfstate-unmatched", sourceName: "data.terraform_remote_state.orphan", sourceKey: "tfstate-unmatched", sourceRepo: "repo:tenant-a", sourceMatched: false, targetID: "backend-a", targetName: "s3://net-state", targetKey: "backend-a", targetRepo: "repo:tenant-a-platform"},
		{verb: "READS_REMOTE_STATE", sourceLabel: "TerraformStateResource", sourceID: "tfstate-cross", sourceName: "data.terraform_remote_state.secret", sourceKey: "tfstate-cross", sourceRepo: "repo:tenant-a", sourceMatched: true, targetID: "backend-b", targetName: "s3://tenant-b-state", targetKey: "backend-b", targetRepo: "repo:tenant-b"},
	}
	reader := &parityEdgesGraphReader{edges: fixtures}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

	// Catalog exposes both verbs in the infra layer with whole-graph counts.
	req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/catalog", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.getRelationshipsCatalog(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog status = %d, want 200", rec.Code)
	}
	var catBody map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &catBody)
	tiles := map[string]map[string]any{}
	for _, rawTile := range envelopeData(t, catBody)["verbs"].([]any) {
		tile := rawTile.(map[string]any)
		tiles[tile["verb"].(string)] = tile
	}
	for verb, wantCount := range map[string]int{"SATISFIED_BY": 2, "READS_REMOTE_STATE": 3} {
		tile, ok := tiles[verb]
		if !ok {
			t.Fatalf("catalog missing verb %s", verb)
		}
		if tile["layer"] != "infra" {
			t.Fatalf("%s layer = %v, want infra", verb, tile["layer"])
		}
		if int(tile["count"].(float64)) != wantCount {
			t.Fatalf("%s count = %v, want %d", verb, tile["count"], wantCount)
		}
		if !querycontract.RelationshipVerbTargetAttributable(verb) {
			t.Fatalf("%s must be target-attributable", verb)
		}
	}

	tenantA := &AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		AllowedRepositoryIDs: []string{"repo:tenant-a", "repo:tenant-a-platform"},
	}
	// SATISFIED_BY scoped hides cross-tenant XRD target.
	code, body := postRelationshipEdges(t, handler, map[string]any{"verb": "SATISFIED_BY"}, tenantA)
	if code != http.StatusOK {
		t.Fatalf("SATISFIED_BY scoped status = %d, want 200", code)
	}
	edges := envelopeData(t, body)["edges"].([]any)
	if len(edges) != 1 || edges[0].(map[string]any)["target_id"] != "xrd-a" {
		t.Fatalf("SATISFIED_BY scoped edges = %#v, want only claim-a -> xrd-a", edges)
	}

	// READS_REMOTE_STATE scoped hides unmatched state resource and cross-tenant backend.
	code, body = postRelationshipEdges(t, handler, map[string]any{"verb": "READS_REMOTE_STATE"}, tenantA)
	if code != http.StatusOK {
		t.Fatalf("READS_REMOTE_STATE scoped status = %d, want 200", code)
	}
	edges = envelopeData(t, body)["edges"].([]any)
	if len(edges) != 1 || edges[0].(map[string]any)["source_id"] != "tfstate-a" {
		t.Fatalf("READS_REMOTE_STATE scoped edges = %#v, want only matched tenant-a edge", edges)
	}
	// Verify Cypher binds MATCHES_STATE on source and repo_id on target.
	reader.mu.Lock()
	lastCypher := reader.calls[len(reader.calls)-1].cypher
	reader.mu.Unlock()
	if !strings.Contains(lastCypher, "MATCHES_STATE") || !strings.Contains(lastCypher, "t.repo_id IN $allowed_repository_ids") {
		t.Fatalf("READS_REMOTE_STATE scoped cypher missing endpoint bindings:\n%s", lastCypher)
	}
}

func TestGetRelationshipEdgesMultiPageCursorWalkAcrossMultiAnchorBoundary(t *testing.T) {
	t.Parallel()

	fixtures := []parityEdgeFixture{
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceID: "repo:a", sourceName: "a", sourceKey: "repo:a", targetID: "repo:x", targetName: "x", targetKey: "repo:x"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceID: "repo:a", sourceName: "a", sourceKey: "repo:a", targetID: "repo:y", targetName: "y", targetKey: "repo:y"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceID: "repo:b", sourceName: "b", sourceKey: "repo:b", targetID: "repo:z", targetName: "z", targetKey: "repo:z"},
		{verb: "DEPENDS_ON", sourceLabel: "Workload", sourceID: "wl:1", sourceName: "w1", sourceKey: "wl:1", targetID: "wl:2", targetName: "w2", targetKey: "wl:2"},
		{verb: "DEPENDS_ON", sourceLabel: "Workload", sourceID: "wl:2", sourceName: "w2", sourceKey: "wl:2", targetID: "wl:3", targetName: "w3", targetKey: "wl:3"},
	}
	reader := &parityEdgesGraphReader{edges: fixtures}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

	walk := func() []string {
		var seen []string
		var cursor string
		for page := 0; page < 10; page++ {
			reqBody := map[string]any{"verb": "DEPENDS_ON", "limit": 2}
			if cursor != "" {
				reqBody["cursor"] = cursor
			}
			code, body := postRelationshipEdges(t, handler, reqBody, nil)
			if code != http.StatusOK {
				t.Fatalf("page %d status = %d, want 200: %#v", page, code, body)
			}
			data := envelopeData(t, body)
			for _, rawEdge := range data["edges"].([]any) {
				e := rawEdge.(map[string]any)
				seen = append(seen, e["source_id"].(string)+"->"+e["target_id"].(string))
			}
			hasMore, _ := data["has_more"].(bool)
			truncated, _ := data["truncated"].(bool)
			if hasMore != truncated {
				t.Fatalf("page %d has_more=%t != truncated=%t", page, hasMore, truncated)
			}
			next, hasNext := data["next_cursor"].(string)
			if !hasMore {
				if hasNext {
					t.Fatalf("terminal page %d unexpectedly emitted next_cursor=%q", page, next)
				}
				break
			}
			if !hasNext || next == "" {
				t.Fatalf("truncated page %d missing next_cursor", page)
			}
			cursor = next
		}
		return seen
	}

	firstWalk := walk()
	want := []string{"repo:a->repo:x", "repo:a->repo:y", "repo:b->repo:z", "wl:1->wl:2", "wl:2->wl:3"}
	if !slices.Equal(firstWalk, want) {
		t.Fatalf("first multi-page walk = %v, want %v", firstWalk, want)
	}
	// Repeat to verify determinism.
	if secondWalk := walk(); !slices.Equal(secondWalk, want) {
		t.Fatalf("second multi-page walk = %v, want %v", secondWalk, want)
	}
	// Once cursor reaches Workload, the Repository branch is skipped.
	reader.mu.Lock()
	lastCall := reader.calls[len(reader.calls)-1].cypher
	reader.mu.Unlock()
	if strings.Contains(lastCall, "(s:Repository)") {
		t.Fatalf("Workload continuation query should skip exhausted Repository branch:\n%s", lastCall)
	}

	// Verify scoped grant stays enforced across continuation pages (no leak on page 2).
	scopedFixtures := []parityEdgeFixture{
		{verb: "SATISFIED_BY", sourceLabel: "K8sResource", sourceID: "c1", sourceName: "c1", sourceKey: "c1", sourceRepo: "repo:a", targetID: "x1", targetName: "x1", targetKey: "x1", targetRepo: "repo:a"},
		{verb: "SATISFIED_BY", sourceLabel: "K8sResource", sourceID: "c2", sourceName: "c2", sourceKey: "c2", sourceRepo: "repo:b", targetID: "x2", targetName: "x2", targetKey: "x2", targetRepo: "repo:b"},
		{verb: "SATISFIED_BY", sourceLabel: "K8sResource", sourceID: "c3", sourceName: "c3", sourceKey: "c3", sourceRepo: "repo:a", targetID: "x3", targetName: "x3", targetKey: "x3", targetRepo: "repo:a"},
	}
	scopedHandler := &InfraHandler{Neo4j: &parityEdgesGraphReader{edges: scopedFixtures}, Profile: ProfileProduction}
	tenantA := &AuthContext{Mode: AuthModeScoped, TenantID: "t-a", AllowedRepositoryIDs: []string{"repo:a"}}
	code, p1 := postRelationshipEdges(t, scopedHandler, map[string]any{"verb": "SATISFIED_BY", "limit": 1}, tenantA)
	if code != http.StatusOK || envelopeData(t, p1)["has_more"] != true {
		t.Fatalf("scoped page 1 = %d %#v", code, p1)
	}
	code, p2 := postRelationshipEdges(t, scopedHandler, map[string]any{"verb": "SATISFIED_BY", "limit": 1, "cursor": envelopeData(t, p1)["next_cursor"]}, tenantA)
	if code != http.StatusOK {
		t.Fatalf("scoped page 2 status = %d", code)
	}
	p2Data := envelopeData(t, p2)
	p2Edges := p2Data["edges"].([]any)
	if len(p2Edges) != 1 || p2Edges[0].(map[string]any)["source_id"] != "c3" || p2Data["has_more"] != false {
		t.Fatalf("scoped page 2 = %#v, want only c3 with has_more=false", p2Data)
	}
}

func TestGetRelationshipEdgesRejectsMalformedAndMismatchedCursors(t *testing.T) {
	t.Parallel()

	handler := &InfraHandler{Neo4j: &parityEdgesGraphReader{}, Profile: ProfileProduction}
	encode := func(raw string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(raw))
	}
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{name: "empty cursor", payload: map[string]any{"verb": "CALLS", "cursor": ""}},
		{name: "whitespace cursor", payload: map[string]any{"verb": "CALLS", "cursor": "   "}},
		{name: "invalid base64", payload: map[string]any{"verb": "CALLS", "cursor": "%%%bad%%%"}},
		{name: "empty json object", payload: map[string]any{"verb": "CALLS", "cursor": encode(`{}`)}},
		{name: "unknown field", payload: map[string]any{"verb": "CALLS", "cursor": encode(`{"v":1,"verb":"CALLS","source_label":"Function","source_key":"a","target_key":"b","extra":true}`)}},
		{name: "wrong verb", payload: map[string]any{"verb": "SATISFIED_BY", "cursor": encode(`{"v":1,"verb":"CALLS","source_label":"Function","source_key":"a","target_key":"b"}`)}},
		{name: "wrong source_tool", payload: map[string]any{"verb": "DEPENDS_ON", "source_tool": "terraform", "cursor": encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"helm","source_label":"Repository","source_key":"a","target_key":"b"}`)}},
		{name: "disallowed source_label", payload: map[string]any{"verb": "READS_REMOTE_STATE", "cursor": encode(`{"v":1,"verb":"READS_REMOTE_STATE","source_label":"Repository","source_key":"a","target_key":"b"}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, body := postRelationshipEdges(t, handler, tc.payload, nil)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%#v", code, body)
			}
		})
	}
}

func TestRelationshipEdgesOpenAPIIncludesCursorAndHasMoreContract(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	reqProps := digSpec(t, spec,
		"paths", "/api/v0/relationships/edges", "post", "requestBody",
		"content", "application/json", "schema", "properties").(map[string]any)
	if _, ok := reqProps["cursor"]; !ok {
		t.Fatal("OpenAPI POST /api/v0/relationships/edges requestBody missing cursor property")
	}
	respProps := digSpec(t, spec,
		"paths", "/api/v0/relationships/edges", "post", "responses", "200",
		"content", "application/json", "schema", "properties").(map[string]any)
	for _, key := range []string{"has_more", "next_cursor", "truncated"} {
		if _, ok := respProps[key]; !ok {
			t.Fatalf("OpenAPI POST /api/v0/relationships/edges 200 response missing %q", key)
		}
	}
}
