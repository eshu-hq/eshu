// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// endpointContextProjections are the six additive endpoint-context columns
// every edge-slice branch projects from the already-matched s and t nodes.
var endpointContextProjections = []string{
	"labels(s)[0] AS source_node_label",
	"s.repo_id AS source_repo_id",
	"coalesce(s.relative_path, s.path) AS source_file_path",
	"labels(t)[0] AS target_node_label",
	"t.repo_id AS target_repo_id",
	"coalesce(t.relative_path, t.path) AS target_file_path",
}

// TestRelationshipEdgesCypherProjectsEndpointContext pins that both the
// single-anchor statement and the multi-anchor CALL { ... UNION ALL ... }
// outer RETURN carry the endpoint-context columns, and that no extra MATCH
// hop was added to fetch them.
func TestRelationshipEdgesCypherProjectsEndpointContext(t *testing.T) {
	t.Parallel()

	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	for _, verb := range []string{"CALLS", "IMPORTS", "DEPENDS_ON"} {
		entry := relationshipVerbByName[verb]
		cypher := relationshipEdgesCypher(entry, access)
		for _, want := range endpointContextProjections {
			if !strings.Contains(cypher, want) {
				t.Fatalf("%s edge cypher missing %q:\n%s", verb, want, cypher)
			}
		}
		if got, want := strings.Count(cypher, "MATCH "), len(entry.sourceAnchors()); got != want {
			t.Fatalf("%s edge cypher MATCH count = %d, want %d (no extra hops):\n%s", verb, got, want, cypher)
		}
	}

	multi := relationshipEdgesCypher(relationshipVerbByName["DEPENDS_ON"], access)
	outer := multi[strings.LastIndex(multi, "}\nRETURN"):]
	for _, column := range []string{"source_node_label", "source_repo_id", "source_file_path", "target_node_label", "target_repo_id", "target_file_path"} {
		if !strings.Contains(outer, column) {
			t.Fatalf("multi-anchor outer RETURN missing %q:\n%s", column, outer)
		}
	}
	// The anchor label literal must keep its name so cursor encoding still
	// reads the branch anchor, never labels(s)[0].
	if !strings.Contains(multi, "'Repository' AS source_label") {
		t.Fatalf("multi-anchor branch lost the anchor source_label literal:\n%s", multi)
	}
	single := relationshipEdgesCypher(relationshipVerbByName["CALLS"], access)
	if strings.Contains(single, " AS source_label") {
		t.Fatalf("single-anchor cypher must not project source_label (cursor default):\n%s", single)
	}
}

// TestRelationshipEdgesDecodeEndpointContext proves the handler surfaces the
// endpoint-context fields, falls back to the multi-anchor source_label when
// labels(s)[0] is absent, and omits a file path equal to the endpoint name.
func TestRelationshipEdgesDecodeEndpointContext(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{
			"source_id": "file:a", "source_name": "src/a.go", "target_id": "mod:b", "target_name": "fmt",
			"source_node_label": "File", "source_repo_id": "repo-1", "source_file_path": "src/a.go",
			"target_node_label": "Module", "target_repo_id": "repo-2", "target_file_path": "vendor/fmt/doc.go",
		},
		{
			"source_id": "fn:1", "source_name": "Handle", "target_id": "fn:2", "target_name": "Serve",
			"source_label": "Workload", "source_repo_id": "repo-1", "source_file_path": "cmd/main.go",
			"target_node_label": "Function", "target_file_path": "Serve",
		},
	}
	reader := &fakeRelationshipsGraphReader{edgesByVerb: map[string][]map[string]any{"IMPORTS": rows}}
	handler := &InfraHandler{Neo4j: reader, Profile: ProfileProduction}

	body, _ := json.Marshal(map[string]any{"verb": "IMPORTS"})
	req := httptest.NewRequest(http.MethodPost, "/api/v0/relationships/edges", bytes.NewReader(body))
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.getRelationshipEdges(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	edges := env.Data.(map[string]any)["edges"].([]any)
	if len(edges) != 2 {
		t.Fatalf("edges = %d, want 2", len(edges))
	}
	first := edges[0].(map[string]any)
	wantFirst := map[string]any{
		"source_label": "File", "source_repo_id": "repo-1",
		"target_label": "Module", "target_repo_id": "repo-2", "target_file_path": "vendor/fmt/doc.go",
	}
	for key, want := range wantFirst {
		if first[key] != want {
			t.Fatalf("edges[0][%s] = %v, want %v", key, first[key], want)
		}
	}
	if _, ok := first["source_file_path"]; ok {
		t.Fatalf("edges[0] source_file_path must be omitted when it equals source_name: %v", first)
	}
	second := edges[1].(map[string]any)
	if second["source_label"] != "Workload" {
		t.Fatalf("edges[1] source_label = %v, want Workload (anchor fallback)", second["source_label"])
	}
	if second["source_file_path"] != "cmd/main.go" {
		t.Fatalf("edges[1] source_file_path = %v, want cmd/main.go", second["source_file_path"])
	}
	if _, ok := second["target_file_path"]; ok {
		t.Fatalf("edges[1] target_file_path must be omitted when it equals target_name: %v", second)
	}
	if _, ok := second["target_repo_id"]; ok {
		t.Fatalf("edges[1] target_repo_id must be omitted when empty: %v", second)
	}
}

// TestRelationshipEdgesCursorIgnoresNodeLabel proves the next_cursor keeps
// the anchor label even when the source node's first label differs, so the
// continuation token still decodes against the verb's anchor set.
func TestRelationshipEdgesCursorIgnoresNodeLabel(t *testing.T) {
	t.Parallel()

	entry := relationshipVerbByName["CALLS"]
	last := map[string]any{
		"cursor_source_key": "fn:9", "cursor_target_key": "fn:10",
		"source_node_label": "Method", "source_id": "fn:9", "target_id": "fn:10",
	}
	token, err := encodeRelationshipEdgeNextCursor(entry, "", nil, last)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	decoded, err := pagination.DecodeRelationshipEdgeCursor(token, entry.verb, "", entry.sourceAnchorLabels())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.SourceLabel != "Function" {
		t.Fatalf("cursor SourceLabel = %q, want Function", decoded.SourceLabel)
	}
}
