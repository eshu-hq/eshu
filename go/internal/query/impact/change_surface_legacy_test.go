// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// TestChangeSurfaceTraversalQueriesAreNornicDBSafe guards the #5287 fix: both
// change-surface impact traversals must be single-anchor-clause reads. The
// pinned NornicDB build mis-executes a second MATCH / OPTIONAL MATCH / WITH /
// UNWIND / RETURN DISTINCT between the anchor and the projection (the investigate
// read returned zero rows and the legacy read returned a single all-null row),
// and a `[rel IN relationships(path) | rel.<prop>]` comprehension stringifies
// the edge map. Returning the raw relationships(path) list and unwinding in Go is
// the safe shape.
func TestChangeSurfaceTraversalQueriesAreNornicDBSafe(t *testing.T) {
	t.Parallel()

	envClause := changeSurfaceEnvironmentClause("prod")
	queries := map[string]string{
		"investigate":     fmt.Sprintf(changeSurfaceInvestigateCypher, "(start:Workload {id: $target_id})", 4, 4, ""),
		"investigate+env": fmt.Sprintf(changeSurfaceInvestigateCypher, "(start:Workload {id: $target_id})", 4, 4, envClause),
		"legacy":          fmt.Sprintf(changeSurfaceLegacyCypher, "(start:Workload {id: $target_id})", 4, 4, ""),
		"legacy+env":      fmt.Sprintf(changeSurfaceLegacyCypher, "(start:Workload {id: $target_id})", 4, 4, envClause),
	}
	for name, q := range queries {
		if got := strings.Count(q, "MATCH"); got != 1 {
			t.Errorf("%s must use exactly one MATCH (multi-clause corrupts on NornicDB), got %d: %s", name, got, q)
		}
		for _, banned := range []string{"RETURN DISTINCT", "OPTIONAL", "UNWIND", "WITH ", "| rel."} {
			if strings.Contains(q, banned) {
				t.Errorf("%s must not contain %q (corrupts on the pinned NornicDB): %s", name, banned, q)
			}
		}
	}
	// The legacy read must project the raw relationships list for the Go-side
	// per-edge unwind (never a rel-property comprehension).
	if !strings.Contains(queries["legacy"], "relationships(path) as rels") {
		t.Errorf("legacy read must project relationships(path) for the Go unwind: %s", queries["legacy"])
	}
	if !strings.Contains(queries["investigate"], "relationships(path) as rels") {
		t.Errorf("investigate read must project relationships(path) for direction validation: %s", queries["investigate"])
	}
}

// TestChangeSurfaceRelEdgesDecodesBothBackendShapes guards the #5287 review P1:
// relationships(path) is serialized differently by the two backends — the Neo4j
// Go driver returns neo4j.Relationship values, while NornicDB returns a
// map[string]any with a nested properties map. Both must decode to the same
// per-edge provenance, or the legacy read silently drops every hop on one
// backend.
func TestChangeSurfaceRelEdgesDecodesBothBackendShapes(t *testing.T) {
	t.Parallel()

	rel := neo4jdriver.Relationship{Type: "DEPENDS_ON", Props: map[string]any{"confidence": 0.9, "reason": "import"}}
	cases := map[string]any{
		"neo4j.Relationship": []any{rel},
		"*neo4j.Relationship": []any{
			&rel,
			(*neo4jdriver.Relationship)(nil),
		},
		"nornicdb map": []any{
			map[string]any{"type": "DEPENDS_ON", "properties": map[string]any{"confidence": 0.9, "reason": "import"}},
		},
	}
	for name, raw := range cases {
		edges := changeSurfaceRelEdges(raw)
		if len(edges) != 1 {
			t.Fatalf("%s: got %d edges, want 1", name, len(edges))
		}
		e := edges[0]
		if e.relType != "DEPENDS_ON" {
			t.Errorf("%s: relType = %q, want DEPENDS_ON", name, e.relType)
		}
		if !e.hasConfidence || e.confidence != 0.9 {
			t.Errorf("%s: confidence = %v (has=%v), want 0.9", name, e.confidence, e.hasConfidence)
		}
		if e.reason != "import" {
			t.Errorf("%s: reason = %q, want import", name, e.reason)
		}
	}
}

// TestFindChangeSurfaceImpactRowsDedupsConfidenceStably guards the #5287 review
// P2: the per-edge dedup key must encode an unset confidence distinctly from an
// explicit 0.0 and collapse true duplicates. A `%v` of a missing map value
// formats as "<nil>" while 0.0 formats as "0", so a stable sentinel is used.
func TestFindChangeSurfaceImpactRowsDedupsConfidenceStably(t *testing.T) {
	t.Parallel()

	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if !strings.Contains(cypher, "relationships(path)") {
				return nil, nil
			}
			// One impacted path carrying three edges of the same type/reason/depth:
			// two with confidence 0.0 (must collapse) and one with confidence unset
			// (must stay distinct from the 0.0 edges).
			return []map[string]any{
				{"id": "repo:x", "name": "x", "labels": []any{"Repository"}, "depth": int64(1), "rels": []any{
					map[string]any{"type": "DEFINES", "properties": map[string]any{"confidence": 0.0, "reason": "r"}},
					map[string]any{"type": "DEFINES", "properties": map[string]any{"reason": "r"}},
					map[string]any{"type": "DEFINES", "properties": map[string]any{"confidence": 0.0, "reason": "r"}},
				}},
			}, nil
		},
	}
	handler := &Handler{Neo4j: graph}
	rows, _, err := handler.FindChangeSurfaceImpactRows(t.Context(), ChangeSurfaceTargetCandidate{ID: "wl:s", Labels: []string{"Workload"}}, "", 4, 50, querycontract.RepositoryAccessFilter{AllScopes: true})
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d entries, want 2 (the two 0.0 edges collapse; the unset edge stays distinct): %#v", len(rows), rows)
	}
	var sawZero, sawUnset bool
	for _, row := range rows {
		if _, ok := row["confidence"]; ok {
			sawZero = true
		} else {
			sawUnset = true
		}
	}
	if !sawZero || !sawUnset {
		t.Fatalf("want one 0.0-confidence entry and one unset-confidence entry, got %#v", rows)
	}
}

// legacyChangeSurfaceGraph records every Run call so a test can assert the
// resolver-then-traversal call shape and reply with a scripted row set per call.
type legacyChangeSurfaceGraph struct {
	calls   []changeSurfaceRunCall
	handler func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (g *legacyChangeSurfaceGraph) Run(
	_ context.Context,
	cypher string,
	params map[string]any,
) ([]map[string]any, error) {
	g.calls = append(g.calls, changeSurfaceRunCall{cypher: cypher, params: params})
	if g.handler != nil {
		return g.handler(cypher, params)
	}
	return nil, nil
}

func (g *legacyChangeSurfaceGraph) RunSingle(
	context.Context,
	string,
	map[string]any,
) (map[string]any, error) {
	return nil, nil
}

func decodeLegacyChangeSurfaceData(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T, want map[string]any", envelope.Data)
	}
	return data
}

// TestFindChangeSurfaceServiceKindAnchorsLabeledStartAndBoundsDepth proves the
// service-kind hang fix (#3384): the start node MUST be resolved via a
// label-anchored indexed lookup and the traversal MUST anchor a labeled start
// node with a bounded, parameterized depth. The prior unlabeled
// `MATCH (start) WHERE start.id = $target_id` + hardcoded `*1..8` forced a
// full-node scan plus an 8-hop neighborhood explosion on a dense Workload node.
func TestFindChangeSurfaceServiceKindAnchorsLabeledStartAndBoundsDepth(t *testing.T) {
	t.Parallel()

	var traversalCalls []changeSurfaceRunCall
	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			// Resolver probe: label-anchored Workload lookup by id.
			if strings.Contains(cypher, "MATCH (n:Workload {id:") {
				return []map[string]any{
					{"id": "workload:orders-api", "name": "orders", "labels": []any{"Workload"}, "repo_id": "repo-api"},
				}, nil
			}
			// Traversal: the bounded impact expansion. Each path row carries the
			// raw relationships(path) list; the handler unwinds per-edge provenance
			// in Go (the pinned NornicDB corrupts a rel-property comprehension).
			if strings.Contains(cypher, "relationships(path)") {
				traversalCalls = append(traversalCalls, changeSurfaceRunCall{cypher: cypher, params: params})
				return []map[string]any{
					{"id": "repo:billing", "name": "billing", "labels": []any{"Repository"}, "environment": "prod", "depth": int64(1), "rels": []any{
						map[string]any{"type": "DEFINES", "properties": map[string]any{"confidence": 0.9, "reason": "definition"}},
					}},
					{"id": "repo:ledger", "name": "ledger", "labels": []any{"Repository"}, "environment": "prod", "depth": int64(2), "rels": []any{
						map[string]any{"type": "CALLS", "properties": map[string]any{"confidence": 0.8, "reason": "rpc"}},
					}},
				}, nil
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/change-surface",
		bytes.NewBufferString(`{"kind":"service","target":"orders","environment":"prod","max_depth":3,"limit":50}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.findChangeSurface(rec, req)

	data := decodeLegacyChangeSurfaceData(t, rec)

	// Root cause (a): start node MUST be resolved by an indexed, label-anchored
	// MATCH, never an unlabeled all-node scan.
	if len(traversalCalls) == 0 {
		t.Fatalf("traversal query was never issued; calls = %+v", graph.calls)
	}
	for _, call := range traversalCalls {
		if strings.Contains(call.cypher, "MATCH (start) WHERE start.id") {
			t.Fatalf("traversal must not anchor an unlabeled start node (all-node scan): %s", call.cypher)
		}
		if !strings.Contains(call.cypher, "(start:Workload {id:") {
			t.Fatalf("traversal must anchor the resolved label in the start MATCH: %s", call.cypher)
		}
	}
	// Root cause (b): depth MUST be bounded by the requested/clamped max_depth,
	// not the hardcoded 8. max_depth=3 reads exactly depths 1..3, one
	// statement each; the fake serves two rows per depth against the
	// limit+1 probe of 51, so no depth exhausts and all three run.
	if got, want := changeSurfaceDepthCallDepths(traversalCalls), []int{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("traversal depths = %v, want %v", got, want)
	}
	deepest := traversalCalls[len(traversalCalls)-1].cypher
	if !strings.Contains(deepest, "*3..3]") {
		t.Fatalf("traversal depth must honor max_depth=3, got: %s", deepest)
	}
	if strings.Contains(deepest, "*1..") {
		t.Fatalf("traversal must read one exact depth per statement, got: %s", deepest)
	}
	// Over-fetch by one row to detect truncation honestly: the first depth
	// carries limit+1 and each depth carries the remaining need.
	if got, want := traversalCalls[0].params["limit"], 51; got != want {
		t.Fatalf("first traversal limit = %#v, want limit+1 = %#v", got, want)
	}
	wantLimits := []int{51, 49, 47}
	for i, call := range traversalCalls {
		if got := call.params["limit"]; got != wantLimits[i] {
			t.Fatalf("traversal %d limit = %#v, want %#v", i, got, wantLimits[i])
		}
	}

	// Accuracy: per-relationship fields stay in the response (legacy contract).
	impacted, ok := data["impacted"].([]any)
	if !ok || len(impacted) != 2 {
		t.Fatalf("impacted = %#v, want two rows", data["impacted"])
	}
	first, _ := impacted[0].(map[string]any)
	if got, want := first["reason"], "definition"; got != want {
		t.Fatalf("impacted[0].reason = %#v, want %#v (per-rel fields must be preserved)", got, want)
	}
	if _, ok := first["confidence"]; !ok {
		t.Fatalf("impacted[0] must preserve confidence field: %#v", first)
	}
	if got, want := data["count"], float64(2); got != want {
		t.Fatalf("count = %#v, want %#v", got, want)
	}
}

// TestFindChangeSurfaceClampsMaxDepth proves max_depth is defaulted and clamped
// to the bounded range so an attacker/caller cannot reintroduce the deep scan.
func TestFindChangeSurfaceClampsMaxDepth(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		body      string
		wantDepth string
	}{
		{"default_when_absent", `{"kind":"service","target":"orders"}`, "*4..4]"},
		{"clamped_when_over_max", `{"kind":"service","target":"orders","max_depth":99}`, "*8..8]"},
		{"floored_when_zero", `{"kind":"service","target":"orders","max_depth":0}`, "*4..4]"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var traversalCypher string
			graph := &legacyChangeSurfaceGraph{
				handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "MATCH (n:Workload {id:") {
						return []map[string]any{
							{"id": "workload:orders", "name": "orders", "labels": []any{"Workload"}},
						}, nil
					}
					if strings.Contains(cypher, "relationships(path)") {
						traversalCypher = cypher
					}
					return nil, nil
				},
			}
			handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/change-surface", bytes.NewBufferString(tc.body))
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			handler.findChangeSurface(rec, req)
			decodeLegacyChangeSurfaceData(t, rec)
			// The empty fake exhausts no depth, so traversalCypher is the
			// deepest exact-depth statement: the bound is honored when that
			// statement reads exactly the clamped max depth.
			if !strings.Contains(traversalCypher, tc.wantDepth) {
				t.Fatalf("traversal depth = %q, want contains %q", traversalCypher, tc.wantDepth)
			}
			if strings.Contains(traversalCypher, "*1..") {
				t.Fatalf("traversal must read one exact depth per statement, got: %s", traversalCypher)
			}
		})
	}
}

// TestFindChangeSurfaceReportsTruncationWithOverfetch proves the handler
// surfaces truncation honestly when the backend held more rows than the bound.
func TestFindChangeSurfaceReportsTruncationWithOverfetch(t *testing.T) {
	t.Parallel()

	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (n:Workload {id:") {
				return []map[string]any{{"id": "workload:orders", "name": "orders", "labels": []any{"Workload"}}}, nil
			}
			if strings.Contains(cypher, "relationships(path)") {
				// Backend returns limit+1 distinct impacted paths (over-fetch) ->
				// truncated. Each carries one edge in relationships(path).
				rows := make([]map[string]any, 0, 3)
				for i := 0; i < 3; i++ {
					rows = append(rows, map[string]any{"id": "repo:" + string(rune('a'+i)), "name": "r" + string(rune('a'+i)), "labels": []any{"Repository"}, "depth": int64(1), "rels": []any{
						map[string]any{"type": "DEFINES", "properties": map[string]any{"confidence": 0.9, "reason": "definition"}},
					}})
				}
				return rows, nil
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/change-surface",
		bytes.NewBufferString(`{"kind":"service","target":"orders","limit":2}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.findChangeSurface(rec, req)

	data := decodeLegacyChangeSurfaceData(t, rec)
	impacted, ok := data["impacted"].([]any)
	if !ok || len(impacted) != 2 {
		t.Fatalf("impacted = %#v, want trimmed to two rows", data["impacted"])
	}
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if got, want := data["limit"], float64(2); got != want {
		t.Fatalf("limit = %#v, want %#v", got, want)
	}
}

// TestFindChangeSurfaceBareTargetUsesLabeledProbesNotUnlabeledScan proves a
// request with no kind (existing MCP/HTTP callers send only target) still
// resolves through label-anchored probes and never falls back to an unlabeled
// all-node scan for either resolution or traversal.
func TestFindChangeSurfaceBareTargetUsesLabeledProbesNotUnlabeledScan(t *testing.T) {
	t.Parallel()

	var traversalCypher string
	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			// Repository resolves on a later labeled probe.
			if strings.Contains(cypher, "MATCH (n:Repository {id:") {
				return []map[string]any{{"id": "repo:payments", "name": "payments", "labels": []any{"Repository"}}}, nil
			}
			if strings.Contains(cypher, "relationships(path)") {
				traversalCypher = cypher
				return []map[string]any{{"id": "repo:billing", "name": "billing", "labels": []any{"Repository"}, "depth": int64(1), "rels": []any{map[string]any{"type": "DEPENDS_ON", "properties": map[string]any{"confidence": 0.9, "reason": "import"}}}}}, nil
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/change-surface",
		bytes.NewBufferString(`{"target":"repo:payments","limit":10}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.findChangeSurface(rec, req)

	data := decodeLegacyChangeSurfaceData(t, rec)
	if strings.Contains(traversalCypher, "(start:Repository {id:") == false {
		t.Fatalf("bare-target traversal must anchor the resolved Repository label: %s", traversalCypher)
	}
	// No probe nor traversal may use an unlabeled anchor.
	for _, call := range graph.calls {
		if strings.Contains(call.cypher, "MATCH (n) WHERE n.id") || strings.Contains(call.cypher, "MATCH (start) WHERE start.id") {
			t.Fatalf("no query may anchor an unlabeled node (all-node scan): %s", call.cypher)
		}
	}
	if impacted, ok := data["impacted"].([]any); !ok || len(impacted) != 1 {
		t.Fatalf("impacted = %#v, want one row", data["impacted"])
	}
}

// TestFindChangeSurfaceBareTargetPrefersExactIdOverNameCollision proves the
// bare (no-kind) legacy path resolves by exact identity across labels BEFORE any
// name fallback. The old handler anchored `MATCH (start) WHERE start.id =
// $target_id`, so a value that is a Repository id always traversed from the
// repository. Codex P2 on #3388 flagged that the generic resolver probed Workload
// name before Repository id, so a repo id that collides with a workload name
// resolved to the wrong node. Here the value is BOTH a Repository id and a
// Workload name; resolution must select the Repository.
func TestFindChangeSurfaceBareTargetPrefersExactIdOverNameCollision(t *testing.T) {
	t.Parallel()

	const collision = "payments"
	var traversalCypher string
	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			target, _ := params["target"].(string)
			// A Workload exists whose NAME equals the value (no Workload id match).
			if strings.Contains(cypher, "MATCH (n:Workload {name:") && target == collision {
				return []map[string]any{{"id": "workload:checkout", "name": collision, "labels": []any{"Workload"}}}, nil
			}
			// A Repository exists whose ID equals the value.
			if strings.Contains(cypher, "MATCH (n:Repository {id:") && target == collision {
				return []map[string]any{{"id": collision, "name": "payments-repo", "labels": []any{"Repository"}}}, nil
			}
			if strings.Contains(cypher, "relationships(path)") {
				traversalCypher = cypher
				return []map[string]any{{"id": "repo:billing", "name": "billing", "labels": []any{"Repository"}, "depth": int64(1), "rels": []any{map[string]any{"type": "DEPENDS_ON", "properties": map[string]any{"confidence": 0.9, "reason": "import"}}}}}, nil
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/change-surface",
		bytes.NewBufferString(`{"target":"`+collision+`","limit":10}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.findChangeSurface(rec, req)

	data := decodeLegacyChangeSurfaceData(t, rec)
	// Exact id (Repository) must win over the colliding Workload name.
	if !strings.Contains(traversalCypher, "(start:Repository {id:") {
		t.Fatalf("exact Repository id must win over colliding Workload name; traversal = %q", traversalCypher)
	}
	if strings.Contains(traversalCypher, "(start:Workload") {
		t.Fatalf("must not resolve to the name-colliding Workload: %q", traversalCypher)
	}
	target, _ := data["target"].(map[string]any)
	if got, want := target["id"], collision; got != want {
		t.Fatalf("resolved target id = %#v, want %#v (the Repository)", got, want)
	}
}

// TestFindChangeSurfaceUnresolvableTargetReturnsEmpty proves a target that
// matches no labeled node returns a bounded empty result rather than scanning.
func TestFindChangeSurfaceUnresolvableTargetReturnsEmpty(t *testing.T) {
	t.Parallel()

	graph := &legacyChangeSurfaceGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "relationships(path)") {
				t.Fatalf("traversal must not run when target is unresolved: %s", cypher)
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/impact/change-surface",
		bytes.NewBufferString(`{"kind":"service","target":"does-not-exist"}`),
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.findChangeSurface(rec, req)

	data := decodeLegacyChangeSurfaceData(t, rec)
	if impacted, ok := data["impacted"].([]any); !ok || len(impacted) != 0 {
		t.Fatalf("impacted = %#v, want empty for unresolved target", data["impacted"])
	}
	if got, want := data["count"], float64(0); got != want {
		t.Fatalf("count = %#v, want 0", got)
	}
}
