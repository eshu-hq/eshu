// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
)

type nullAnchorEdgeFixture struct {
	verb, sourceLabel, sourceID, sourceName, sourceRepo string
	sourceProp                                          *string // nil models Cypher NULL on the anchor property
	targetID, targetName, targetKey, targetRepo         string
	sourceTool                                          string
}

func strPtr(s string) *string { return &s }

// cypherNullSemanticsGraphReader evaluates emitted relationship-edge Cypher
// with Neo4j three-valued NULL logic (`NULL >= $x` -> NULL/false, `NULL OR true`
// -> true, and ascending ORDER BY sorting NULL strictly last).
type cypherNullSemanticsGraphReader struct {
	mu    sync.Mutex
	edges []nullAnchorEdgeFixture
	calls []struct {
		cypher string
		params map[string]any
	}
}

func (r *cypherNullSemanticsGraphReader) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func (r *cypherNullSemanticsGraphReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.mu.Lock()
	r.calls = append(r.calls, struct {
		cypher string
		params map[string]any
	}{cypher, params})
	r.mu.Unlock()

	verb := verbInCypher(cypher)
	limit, _ := params["limit"].(int)
	branches := strings.Split(cypher, "\nUNION ALL\n")

	type projectedRow struct {
		edge            nullAnchorEdgeFixture
		cursorSourceKey any // nil or string, reflecting emitted RETURN projection
	}

	var out []projectedRow
	for _, branch := range branches {
		label := branchSourceLabel(branch, verb)
		if label == "" {
			continue
		}
		whereClause := extractBranchWhere(branch)
		coalescesSourceKey := strings.Contains(branch, ", '') AS cursor_source_key")

		var matched []nullAnchorEdgeFixture
		for _, e := range r.edges {
			if e.verb != verb || e.sourceLabel != label {
				continue
			}
			if whereClause != "" && evalCypherWhere3VL(whereClause, e, params) != triTrue {
				continue
			}
			matched = append(matched, e)
		}
		// Neo4j ascending ORDER BY s.<prop>, <targetKeyExpr> sorts NULL last.
		slices.SortFunc(matched, func(a, b nullAnchorEdgeFixture) int {
			if c := compareNullableString(a.sourceProp, b.sourceProp); c != 0 {
				return c
			}
			return strings.Compare(a.targetKey, b.targetKey)
		})
		if limit > 0 && len(matched) > limit {
			matched = matched[:limit]
		}
		for _, e := range matched {
			var srcKey any
			if e.sourceProp != nil {
				srcKey = *e.sourceProp
			} else if coalescesSourceKey {
				srcKey = ""
			}
			out = append(out, projectedRow{edge: e, cursorSourceKey: srcKey})
		}
	}

	if len(branches) > 1 {
		// Outer ORDER BY source_label, cursor_source_key, cursor_target_key
		// sorts projected cursor_source_key with NULL last (but "" first!).
		slices.SortFunc(out, func(a, b projectedRow) int {
			if c := strings.Compare(a.edge.sourceLabel, b.edge.sourceLabel); c != 0 {
				return c
			}
			if c := compareAnyNullableString(a.cursorSourceKey, b.cursorSourceKey); c != 0 {
				return c
			}
			return strings.Compare(a.edge.targetKey, b.edge.targetKey)
		})
		if limit > 0 && len(out) > limit {
			out = out[:limit]
		}
	}

	rows := make([]map[string]any, 0, len(out))
	for _, item := range out {
		e := item.edge
		rows = append(rows, map[string]any{
			"source_label":      e.sourceLabel,
			"cursor_source_key": item.cursorSourceKey,
			"cursor_target_key": e.targetKey,
			"source_id":         e.sourceID,
			"source_name":       e.sourceName,
			"target_id":         e.targetID,
			"target_name":       e.targetName,
			"source_tool":       e.sourceTool,
		})
	}
	return rows, nil
}

func extractBranchWhere(branch string) string {
	idx := strings.Index(branch, "\nWHERE ")
	if idx < 0 {
		return ""
	}
	rest := branch[idx+len("\nWHERE "):]
	retIdx := strings.Index(rest, "\nRETURN ")
	if retIdx < 0 {
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(rest[:retIdx])
}

func compareNullableString(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1 // NULL sorts last in Cypher ASC
	case b == nil:
		return -1
	default:
		return strings.Compare(*a, *b)
	}
}

func compareAnyNullableString(a, b any) int {
	var pa, pb *string
	if sa, ok := a.(string); ok {
		pa = &sa
	}
	if sb, ok := b.(string); ok {
		pb = &sb
	}
	return compareNullableString(pa, pb)
}

type triBool int

const (
	triFalse triBool = iota
	triNull
	triTrue
)

func triAnd(a, b triBool) triBool {
	if a == triFalse || b == triFalse {
		return triFalse
	}
	if a == triNull || b == triNull {
		return triNull
	}
	return triTrue
}

func triOr(a, b triBool) triBool {
	if a == triTrue || b == triTrue {
		return triTrue
	}
	if a == triNull || b == triNull {
		return triNull
	}
	return triFalse
}

func triFromBool(b bool) triBool {
	if b {
		return triTrue
	}
	return triFalse
}

// evalCypherWhere3VL evaluates boolean combinations of `OR`, `AND`, and
// parenthesized subexpressions with real Cypher three-valued NULL semantics.
func evalCypherWhere3VL(expr string, e nullAnchorEdgeFixture, params map[string]any) triBool {
	expr = strings.TrimSpace(expr)
	for hasOuterParens(expr) {
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}
	if parts := splitTopLevelKeyword(expr, " OR "); len(parts) > 1 {
		acc := triFalse
		for _, part := range parts {
			acc = triOr(acc, evalCypherWhere3VL(part, e, params))
		}
		return acc
	}
	if parts := splitTopLevelKeyword(expr, " AND "); len(parts) > 1 {
		acc := triTrue
		for _, part := range parts {
			acc = triAnd(acc, evalCypherWhere3VL(part, e, params))
		}
		return acc
	}
	return evalCypherAtom3VL(expr, e, params)
}

func hasOuterParens(s string) bool {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	for i := 0; i < len(s)-1; i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return false
			}
		}
	}
	return true
}

func splitTopLevelKeyword(s, kw string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		default:
			if depth == 0 && strings.HasPrefix(s[i:], kw) {
				parts = append(parts, s[start:i])
				start = i + len(kw)
				i = start - 1
			}
		}
	}
	return append(parts, s[start:])
}

func evalCypherAtom3VL(atom string, e nullAnchorEdgeFixture, params map[string]any) triBool {
	atom = strings.TrimSpace(atom)
	switch {
	case strings.HasPrefix(atom, "s.") && strings.HasSuffix(atom, " IS NOT NULL"):
		return triFromBool(e.sourceProp != nil)
	case strings.HasPrefix(atom, "s.") && strings.HasSuffix(atom, " IS NULL"):
		return triFromBool(e.sourceProp == nil)
	case strings.HasPrefix(atom, "s.") && strings.HasSuffix(atom, " >= $cursor_source"):
		if e.sourceProp == nil {
			return triNull
		}
		cs, ok := params["cursor_source"].(string)
		if !ok {
			return triNull
		}
		return triFromBool(*e.sourceProp >= cs)
	case strings.HasPrefix(atom, "s.") && strings.HasSuffix(atom, " > $cursor_source"):
		if e.sourceProp == nil {
			return triNull
		}
		cs, ok := params["cursor_source"].(string)
		if !ok {
			return triNull
		}
		return triFromBool(*e.sourceProp > cs)
	case strings.HasSuffix(atom, " > $cursor_target"):
		ct, ok := params["cursor_target"].(string)
		if !ok {
			return triNull
		}
		return triFromBool(e.targetKey > ct)
	case atom == "r.source_tool = $source_tool":
		tool, _ := params["source_tool"].(string)
		return triFromBool(e.sourceTool == tool)
	case strings.Contains(atom, "s.repo_id IN $allowed_repository_ids"):
		granted := scopedEdgeGrantSet(params)
		_, ok := granted[e.sourceRepo]
		return triFromBool(ok)
	case strings.Contains(atom, "t.repo_id IN $allowed_repository_ids"):
		granted := scopedEdgeGrantSet(params)
		_, ok := granted[e.targetRepo]
		return triFromBool(ok)
	case strings.Contains(atom, "IN $allowed_"):
		// Other scope disjuncts (scope_id / cluster / etc.) evaluate false in repo-grant tests.
		return triFalse
	default:
		return triFalse
	}
}

func walkRelationshipEdgePagesWithAuth(
	t *testing.T,
	handler *InfraHandler,
	verb string,
	sourceTool string,
	limit int,
	auth *AuthContext,
) []string {
	t.Helper()
	var seen []string
	var cursor string
	for page := 0; page < 20; page++ {
		payload := map[string]any{"verb": verb, "limit": limit}
		if sourceTool != "" {
			payload["source_tool"] = sourceTool
		}
		if cursor != "" {
			payload["cursor"] = cursor
		}
		data := postRelationshipEdgesOK(t, handler, payload, auth)
		for _, raw := range data["edges"].([]any) {
			edge := raw.(map[string]any)
			seen = append(seen, edge["source_id"].(string)+"->"+edge["target_id"].(string))
		}
		hasMore, _ := data["has_more"].(bool)
		truncated, _ := data["truncated"].(bool)
		if hasMore != truncated {
			t.Fatalf("%s limit=%d page=%d has_more=%t != truncated=%t", verb, limit, page, hasMore, truncated)
		}
		next, hasNext := data["next_cursor"].(string)
		if !hasMore {
			if hasNext {
				t.Fatalf("%s limit=%d terminal page %d emitted next_cursor=%q", verb, limit, page, next)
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

func TestGetRelationshipEdgesNullAnchorMultiPageWalk(t *testing.T) {
	t.Parallel()

	fixtures := []nullAnchorEdgeFixture{
		{verb: "CALLS", sourceLabel: "Function", sourceProp: strPtr(""), sourceID: "fn-empty", sourceName: "empty", targetID: "t0", targetName: "t0", targetKey: "t0"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: strPtr("fn:a"), sourceID: "fn:a", sourceName: "a", targetID: "t1", targetName: "t1", targetKey: "t1"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: strPtr("fn:b"), sourceID: "fn:b", sourceName: "b", targetID: "t2", targetName: "t2", targetKey: "t2"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: strPtr("fn:c"), sourceID: "fn:c", sourceName: "c", targetID: "t3", targetName: "t3", targetKey: "t3"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: nil, sourceID: "anon-1", sourceName: "anon-1", targetID: "t4", targetName: "t4", targetKey: "t4"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: nil, sourceID: "anon-2", sourceName: "anon-2", targetID: "t5", targetName: "t5", targetKey: "t5"},
		{verb: "CALLS", sourceLabel: "Function", sourceProp: nil, sourceID: "anon-3", sourceName: "anon-3", targetID: "t6", targetName: "t6", targetKey: "t6"},
	}
	want := []string{
		"fn-empty->t0",
		"fn:a->t1",
		"fn:b->t2",
		"fn:c->t3",
		"anon-1->t4",
		"anon-2->t5",
		"anon-3->t6",
	}

	for _, limit := range []int{1, 2, 3, 4, 5, 6, 7} {
		reader := &cypherNullSemanticsGraphReader{edges: fixtures}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
		got := walkRelationshipEdgePagesWithAuth(t, handler, "CALLS", "", limit, nil)
		if !slices.Equal(got, want) {
			t.Errorf("CALLS limit=%d walked %v, want %v", limit, got, want)
		}
	}

	// Verify indexed range-seek stays single-read on full non-null continuation
	// pages and falls back only when non-null rows run short, while null-tail
	// continuation runs a single IS NULL query without $cursor_source.
	reader := &cypherNullSemanticsGraphReader{edges: fixtures}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
	p1 := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "CALLS", "limit": 2}, nil)
	if len(reader.calls) != 1 || !strings.Contains(reader.calls[0].cypher, "s.uid IS NOT NULL") {
		t.Fatalf("page 1 calls = %d, want 1 indexed call; cypher:\n%s", len(reader.calls), reader.calls[0].cypher)
	}
	p2 := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "CALLS", "limit": 2, "cursor": p1["next_cursor"]}, nil)
	// Page 2 has only 2 non-null rows remaining (fn:b, fn:c) <= limit 2, so indexed
	// probe falls back to the complete query and sees anon-1 as the truncation witness.
	if len(reader.calls) != 3 {
		t.Fatalf("after page 2 calls = %d, want 3 (p1 indexed + p2 indexed + p2 fallback)", len(reader.calls))
	}
	if strings.Contains(reader.calls[1].cypher, "OR s.uid IS NULL") {
		t.Fatalf("page 2 indexed probe must stay range-seekable without OR IS NULL:\n%s", reader.calls[1].cypher)
	}
	if !strings.Contains(reader.calls[2].cypher, "OR s.uid IS NULL") {
		t.Fatalf("page 2 fallback must preserve null-anchor rows via OR s.uid IS NULL:\n%s", reader.calls[2].cypher)
	}
	p3 := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "CALLS", "limit": 2, "cursor": p2["next_cursor"]}, nil)
	// Page 3 lands on anon-2 (s.uid IS NULL), so page 4 uses a single null-tail read.
	callsBeforeP4 := len(reader.calls)
	p4 := postRelationshipEdgesOK(t, handler, map[string]any{"verb": "CALLS", "limit": 2, "cursor": p3["next_cursor"]}, nil)
	if len(reader.calls) != callsBeforeP4+1 {
		t.Fatalf("null-tail page 4 made %d calls, want 1", len(reader.calls)-callsBeforeP4)
	}
	p4Call := reader.calls[len(reader.calls)-1]
	if !strings.Contains(p4Call.cypher, "s.uid IS NULL AND ") || strings.Contains(p4Call.cypher, "$cursor_source") {
		t.Fatalf("null-tail page 4 cypher must resume strictly in IS NULL tail:\n%s", p4Call.cypher)
	}
	if p4["has_more"] != false {
		t.Fatalf("page 4 has_more = %v, want false", p4["has_more"])
	}
}

func TestGetRelationshipEdgesMultiAnchorNullAnchorCursorWalk(t *testing.T) {
	t.Parallel()

	fixtures := []nullAnchorEdgeFixture{
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceProp: strPtr("repo:a"), sourceID: "repo:a", sourceName: "a", targetID: "r1", targetName: "r1", targetKey: "r1"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceProp: strPtr("repo:b"), sourceID: "repo:b", sourceName: "b", targetID: "r2", targetName: "r2", targetKey: "r2"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-1", sourceName: "repo-anon-1", targetID: "r3", targetName: "r3", targetKey: "r3"},
		{verb: "DEPENDS_ON", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-2", sourceName: "repo-anon-2", targetID: "r4", targetName: "r4", targetKey: "r4"},
		{verb: "DEPENDS_ON", sourceLabel: "Workload", sourceProp: strPtr("wl:1"), sourceID: "wl:1", sourceName: "w1", targetID: "w1", targetName: "w1", targetKey: "w1"},
		{verb: "DEPENDS_ON", sourceLabel: "Workload", sourceProp: nil, sourceID: "wl-anon-1", sourceName: "wl-anon-1", targetID: "w2", targetName: "w2", targetKey: "w2"},
	}
	want := []string{
		"repo:a->r1",
		"repo:b->r2",
		"repo-anon-1->r3",
		"repo-anon-2->r4",
		"wl:1->w1",
		"wl-anon-1->w2",
	}

	for _, limit := range []int{1, 2, 3, 4, 5, 6} {
		reader := &cypherNullSemanticsGraphReader{edges: fixtures}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
		got := walkRelationshipEdgePagesWithAuth(t, handler, "DEPENDS_ON", "", limit, nil)
		if !slices.Equal(got, want) {
			t.Errorf("DEPENDS_ON limit=%d walked %v, want %v", limit, got, want)
		}
	}
}

func TestGetRelationshipEdgesNullAnchorPreservesScopeAndToolFilters(t *testing.T) {
	t.Parallel()

	fixtures := []nullAnchorEdgeFixture{
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceProp: strPtr("repo:a"), sourceID: "repo:a", sourceName: "a", sourceRepo: "repo:tenant-a", targetID: "t1", targetName: "t1", targetKey: "t1", targetRepo: "repo:tenant-a", sourceTool: "terraform"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-a", sourceName: "anon-a", sourceRepo: "repo:tenant-a", targetID: "t2", targetName: "t2", targetKey: "t2", targetRepo: "repo:tenant-a", sourceTool: "terraform"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-other-tool", sourceName: "other-tool", sourceRepo: "repo:tenant-a", targetID: "t3", targetName: "t3", targetKey: "t3", targetRepo: "repo:tenant-a", sourceTool: "helm"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-tenant-b", sourceName: "tenant-b", sourceRepo: "repo:tenant-b", targetID: "t4", targetName: "t4", targetKey: "t4", targetRepo: "repo:tenant-b", sourceTool: "terraform"},
		{verb: "PROVISIONS_DEPENDENCY_FOR", sourceLabel: "Repository", sourceProp: nil, sourceID: "repo-anon-a-2", sourceName: "anon-a-2", sourceRepo: "repo:tenant-a", targetID: "t5", targetName: "t5", targetKey: "t5", targetRepo: "repo:tenant-a", sourceTool: "terraform"},
	}
	tenantA := &AuthContext{Mode: AuthModeScoped, TenantID: "tenant-a", AllowedRepositoryIDs: []string{"repo:tenant-a"}}
	want := []string{"repo:a->t1", "repo-anon-a->t2", "repo-anon-a-2->t5"}

	for _, limit := range []int{1, 2, 3} {
		reader := &cypherNullSemanticsGraphReader{edges: fixtures}
		handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}
		got := walkRelationshipEdgePagesWithAuth(t, handler, "PROVISIONS_DEPENDENCY_FOR", "terraform", limit, tenantA)
		if !slices.Equal(got, want) {
			raw, _ := json.Marshal(got)
			t.Errorf("scoped+filtered limit=%d walked %s, want %v", limit, raw, want)
		}
	}
}
