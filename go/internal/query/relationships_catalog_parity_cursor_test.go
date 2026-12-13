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
	verb, sourceLabel, sourceID, sourceName, sourceKey, sourceRepo string
	sourceMatched                                                  bool // TerraformStateResource MATCHES_STATE provenance
	targetID, targetName, targetKey, targetRepo                    string
	targetNameOnly                                                 bool // true when target lacks id/uid so coalesce(t.id, t.uid) is NULL
	evidence, sourceTool                                           string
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
		orderBy := branchOrderByLine(branch)
		slices.SortFunc(matched, func(a, b parityEdgeFixture) int {
			return compareBranchOrder(orderBy, a, b)
		})
		if limit > 0 && len(matched) > limit {
			matched = matched[:limit]
		}
		out = append(out, matched...)
	}
	if len(branches) > 1 {
		slices.SortFunc(out, compareParityFixture)
		if limit > 0 && len(out) > limit {
			out = out[:limit]
		}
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

func branchOrderByLine(branch string) string {
	idx := strings.Index(branch, "\nORDER BY ")
	if idx < 0 {
		return ""
	}
	rest := branch[idx+len("\nORDER BY "):]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		return strings.TrimSpace(rest[:nl])
	}
	return strings.TrimSpace(rest)
}

func splitTopLevelCSV(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(parts, strings.TrimSpace(s[start:]))
}

func compareBranchOrder(orderBy string, a, b parityEdgeFixture) int {
	for _, expr := range splitTopLevelCSV(orderBy) {
		var c int
		switch {
		case strings.HasPrefix(expr, "s."):
			c = strings.Compare(a.sourceKey, b.sourceKey)
		case expr == "coalesce(t.id, t.uid)" || expr == "coalesce(t.id, t.uid, t.path)":
			// Cypher ascending ORDER BY sorts NULL last.
			switch {
			case !a.targetNameOnly && b.targetNameOnly:
				return -1
			case a.targetNameOnly && !b.targetNameOnly:
				return 1
			case !a.targetNameOnly && !b.targetNameOnly:
				c = strings.Compare(a.targetID, b.targetID)
			}
		default:
			c = strings.Compare(a.targetKey, b.targetKey)
		}
		if c != 0 {
			return c
		}
	}
	return 0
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

func postRelationshipEdgesOK(t *testing.T, handler *InfraHandler, payload map[string]any, auth *AuthContext) map[string]any {
	t.Helper()
	code, body := postRelationshipEdges(t, handler, payload, auth)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; payload=%#v body=%#v", code, payload, body)
	}
	return envelopeData(t, body)
}

func walkRelationshipEdgePages(t *testing.T, handler *InfraHandler, verb string, limit int, extract func(map[string]any) string) []string {
	t.Helper()
	var seen []string
	var cursor string
	for page := 0; page < 10; page++ {
		reqBody := map[string]any{"verb": verb, "limit": limit}
		if cursor != "" {
			reqBody["cursor"] = cursor
		}
		data := postRelationshipEdgesOK(t, handler, reqBody, nil)
		for _, rawEdge := range data["edges"].([]any) {
			seen = append(seen, extract(rawEdge.(map[string]any)))
		}
		hasMore, _ := data["has_more"].(bool)
		truncated, _ := data["truncated"].(bool)
		if hasMore != truncated {
			t.Fatalf("%s limit=%d page=%d has_more=%t != truncated=%t", verb, limit, page, hasMore, truncated)
		}
		next, hasNext := data["next_cursor"].(string)
		if !hasMore {
			if hasNext {
				t.Fatalf("%s limit=%d terminal page %d unexpectedly emitted next_cursor=%q", verb, limit, page, next)
			}
			break
		}
		if !hasNext || next == "" {
			t.Fatalf("%s limit=%d truncated page %d missing next_cursor", verb, limit, page)
		}
		cursor = next
	}
	return seen
}

func TestDependsOnReturnsRepositoryAndWorkloadEdgesWithGrantIsolation(t *testing.T) {
	t.Parallel()

	fixtures := []parityEdgeFixture{
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceID: "repo:tenant-a-app", sourceName: "tenant-a-app", sourceKey: "repo:tenant-a-app", sourceRepo: "repo:tenant-a-app", targetID: "repo:tenant-a-lib", targetName: "tenant-a-lib", targetKey: "repo:tenant-a-lib", targetRepo: "repo:tenant-a-lib", evidence: "crossplane package dependsOn", sourceTool: "crossplane"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceID: "repo:tenant-a-app", sourceName: "tenant-a-app", sourceKey: "repo:tenant-a-app", sourceRepo: "repo:tenant-a-app", targetID: "repo:tenant-b-secret", targetName: "tenant-b-secret", targetKey: "repo:tenant-b-secret", targetRepo: "repo:tenant-b-secret", evidence: "cross-tenant leak candidate", sourceTool: "crossplane"},
		{verb: "DEPENDS_ON", sourceLabel: "Workload", sourceID: "workload:tenant-a-api", sourceName: "tenant-a-api", sourceKey: "workload:tenant-a-api", sourceRepo: "repo:tenant-a-app", targetID: "workload:tenant-a-db", targetName: "tenant-a-db", targetKey: "workload:tenant-a-db", targetRepo: "repo:tenant-a-lib", evidence: "runtime service call"},
	}
	reader := &parityEdgesGraphReader{edges: fixtures}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

	// Unscoped returns both Repository and Workload edges in sorted source_label order.
	edges := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "DEPENDS_ON"}, nil)["edges"].([]any)
	if len(edges) != 3 {
		t.Fatalf("unscoped DEPENDS_ON edges = %d, want 3 (2 Repository + 1 Workload)", len(edges))
	}
	if first := edges[0].(map[string]any); first["source_id"] != "repo:tenant-a-app" {
		t.Fatalf("first edge source_id = %v, want Repository edge first", first["source_id"])
	}

	// source_tool filter returns repository-level DEPENDS_ON edges stamped with crossplane.
	edges = postRelationshipEdgesOK(t, handler, map[string]any{"verb": "DEPENDS_ON", "source_tool": "crossplane"}, nil)["edges"].([]any)
	if len(edges) != 2 {
		t.Fatalf("filtered DEPENDS_ON edges = %d, want 2 crossplane Repository edges", len(edges))
	}

	// Scoped tenant-a sees its own Repository + Workload edges and never tenant-b's target.
	tenantA := &AuthContext{Mode: AuthModeScoped, TenantID: "tenant-a", AllowedRepositoryIDs: []string{"repo:tenant-a-app", "repo:tenant-a-lib"}}
	edges = postRelationshipEdgesOK(t, handler, map[string]any{"verb": "DEPENDS_ON"}, tenantA)["edges"].([]any)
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

	tenantA := &AuthContext{Mode: AuthModeScoped, TenantID: "tenant-a", AllowedRepositoryIDs: []string{"repo:tenant-a", "repo:tenant-a-platform"}}
	// SATISFIED_BY scoped hides cross-tenant XRD target.
	edges := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "SATISFIED_BY"}, tenantA)["edges"].([]any)
	if len(edges) != 1 || edges[0].(map[string]any)["target_id"] != "xrd-a" {
		t.Fatalf("SATISFIED_BY scoped edges = %#v, want only claim-a -> xrd-a", edges)
	}

	// READS_REMOTE_STATE scoped hides unmatched state resource and cross-tenant backend.
	edges = postRelationshipEdgesOK(t, handler, map[string]any{"verb": "READS_REMOTE_STATE"}, tenantA)["edges"].([]any)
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
		return walkRelationshipEdgePages(t, handler, "DEPENDS_ON", 2, func(e map[string]any) string {
			return e["source_id"].(string) + "->" + e["target_id"].(string)
		})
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
	p1Data := postRelationshipEdgesOK(t, scopedHandler, map[string]any{"verb": "SATISFIED_BY", "limit": 1}, tenantA)
	if p1Data["has_more"] != true {
		t.Fatalf("scoped page 1 = %#v, want has_more=true", p1Data)
	}
	p2Data := postRelationshipEdgesOK(t, scopedHandler, map[string]any{"verb": "SATISFIED_BY", "limit": 1, "cursor": p1Data["next_cursor"]}, tenantA)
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

func TestGetRelationshipEdgesMixedTargetIdentityCursorOrderParity(t *testing.T) {
	t.Parallel()
	// Mix targets with id and name-only targets (coalesce(t.id, t.uid) IS NULL)
	// on one source so ORDER BY / keyset drift drops or repeats rows.
	fixtures := []parityEdgeFixture{
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceID: "repo:tf", sourceName: "tf", sourceKey: "repo:tf", targetID: "repo:b", targetName: "b", targetKey: "repo:b"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceID: "repo:tf", sourceName: "tf", sourceKey: "repo:tf", targetID: "repo:e", targetName: "e", targetKey: "repo:e"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceID: "repo:tf", sourceName: "tf", sourceKey: "repo:tf", targetID: "app-a", targetName: "app-a", targetKey: "app-a", targetNameOnly: true},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceID: "repo:tf", sourceName: "tf", sourceKey: "repo:tf", targetID: "app-c", targetName: "app-c", targetKey: "app-c", targetNameOnly: true},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceID: "repo:tf", sourceName: "tf", sourceKey: "repo:tf", targetID: "repo:z", targetName: "repo:z", targetKey: "repo:z", targetNameOnly: true},
	}
	want := []string{"app-a", "app-c", "repo:b", "repo:e", "repo:z"}
	handler := &InfraHandler{Neo4j: &parityEdgesGraphReader{edges: fixtures}, Profile: ProfileProduction}
	for _, limit := range []int{1, 2, 3, 4} {
		seen := walkRelationshipEdgePages(t, handler, "PROVISIONS_DEPENDENCY_FOR", limit, func(e map[string]any) string {
			return e["target_id"].(string)
		})
		if !slices.Equal(seen, want) {
			t.Errorf("limit=%d walked targets %v, want %v (ORDER BY and keyset cursor drifted)", limit, seen, want)
		}
	}
}
