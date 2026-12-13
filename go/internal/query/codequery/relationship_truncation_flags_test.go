// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/relationships"
)

// truncationFlagsGraph is a NornicDB-shaped graph double for POST
// /api/v0/code/relationships (#7151): the label lookup, the metadata row and
// one one-hop read per direction, with each direction's neighbour count set
// independently so a test can clip one side and leave the other complete.
// The one-hop reads honour the row_limit the leaf binds, exactly like the
// backend's LIMIT, so an over-fetch of one row is what the test observes.
func truncationFlagsGraph(outgoing, incoming int) fakeGraphReader {
	neighbours := func(direction string, count int, limit int) []map[string]any {
		if count > limit {
			count = limit
		}
		rows := make([]map[string]any, 0, count)
		for i := 0; i < count; i++ {
			row := map[string]any{"direction": direction, "type": "CALLS"}
			if direction == "outgoing" {
				row["target_id"] = "fn:callee-" + strconv.Itoa(i)
				row["target_name"] = "callee" + strconv.Itoa(i)
			} else {
				row["source_id"] = "fn:caller-" + strconv.Itoa(i)
				row["source_name"] = "caller" + strconv.Itoa(i)
			}
			rows = append(rows, row)
		}
		return rows
	}
	return fakeGraphReader{
		run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "labels(e) AS labels") && strings.Contains(cypher, "CALL {"):
				return []map[string]any{{"uid": "fn:hub", "id": "fn:hub", "labels": []any{"Function"}}}, nil
			case strings.Contains(cypher, "f.relative_path as file_path"):
				return []map[string]any{{
					"id": "fn:hub", "name": "hub", "labels": []any{"Function"},
					"file_path": "hub.go", "repo_id": "repo-1", "repo_name": "repo-1",
				}}, nil
			case strings.Contains(cypher, "'outgoing' as direction"):
				return neighbours("outgoing", outgoing, params["row_limit"].(int)), nil
			case strings.Contains(cypher, "'incoming' as direction"):
				return neighbours("incoming", incoming, params["row_limit"].(int)), nil
			}
			return nil, nil
		},
	}
}

func postRelationships(t *testing.T, handler *CodeHandler, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/relationships", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.handleRelationships(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

// requireTruncationFlags asserts both advertised flags are present booleans
// with the expected values. A missing key fails: the caller cannot tell a
// complete neighbour list from a clipped one without it.
func requireTruncationFlags(t *testing.T, resp map[string]any, wantOutgoing, wantIncoming bool) {
	t.Helper()
	for key, want := range map[string]bool{"outgoing_truncated": wantOutgoing, "incoming_truncated": wantIncoming} {
		got, ok := resp[key].(bool)
		if !ok {
			t.Fatalf("%s missing or not a boolean in response: %#v", key, resp[key])
		}
		if got != want {
			t.Fatalf("%s = %v, want %v", key, got, want)
		}
	}
}

func TestHandleRelationshipsNornicDBReturnsTruncationFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                           string
		outgoing, incoming             int
		body                           string
		wantLimit, wantOffset          int
		wantTruncated                  bool
		wantOutgoing, wantIncoming     bool
		wantOutgoingLen, wantIncomingN int
		wantNextOffset                 any
	}{
		{
			name: "default page clips both directions over 50", outgoing: 60, incoming: 60,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: true,
			wantOutgoingLen: codemodel.RelationshipsDefaultLimit, wantIncomingN: codemodel.RelationshipsDefaultLimit,
			wantNextOffset: float64(codemodel.RelationshipsDefaultLimit),
		},
		{
			name: "only outgoing clipped at default page", outgoing: codemodel.RelationshipsDefaultLimit + 1, incoming: 3,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: false,
			wantOutgoingLen: codemodel.RelationshipsDefaultLimit, wantIncomingN: 3,
			wantNextOffset: float64(codemodel.RelationshipsDefaultLimit),
		},
		{
			name: "only incoming clipped at default page", outgoing: 3, incoming: codemodel.RelationshipsDefaultLimit + 1,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: true,
			wantOutgoing:  false, wantIncoming: true,
			wantOutgoingLen: 3, wantIncomingN: codemodel.RelationshipsDefaultLimit,
			wantNextOffset: float64(codemodel.RelationshipsDefaultLimit),
		},
		{
			name: "exactly at default page is complete", outgoing: codemodel.RelationshipsDefaultLimit, incoming: codemodel.RelationshipsDefaultLimit,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: false,
			wantOutgoing:  false, wantIncoming: false,
			wantOutgoingLen: codemodel.RelationshipsDefaultLimit, wantIncomingN: codemodel.RelationshipsDefaultLimit,
			wantNextOffset: nil,
		},
		{
			name: "under default page", outgoing: 2, incoming: 1,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: false,
			wantOutgoing:  false, wantIncoming: false,
			wantOutgoingLen: 2, wantIncomingN: 1,
			wantNextOffset: nil,
		},
		{
			name: "direction=outgoing never reads incoming, so it is not truncated", outgoing: 60, incoming: 60,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS","direction":"outgoing"}`,
			wantLimit:     codemodel.RelationshipsDefaultLimit,
			wantOffset:    0,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: false,
			wantOutgoingLen: codemodel.RelationshipsDefaultLimit, wantIncomingN: 0,
			wantNextOffset: float64(codemodel.RelationshipsDefaultLimit),
		},
		{
			name: "explicit max limit 200 exactly complete", outgoing: codemodel.RelationshipsMaxLimit, incoming: codemodel.RelationshipsMaxLimit,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS","limit":200}`,
			wantLimit:     codemodel.RelationshipsMaxLimit,
			wantOffset:    0,
			wantTruncated: false,
			wantOutgoing:  false, wantIncoming: false,
			wantOutgoingLen: codemodel.RelationshipsMaxLimit, wantIncomingN: codemodel.RelationshipsMaxLimit,
			wantNextOffset: nil,
		},
		{
			name: "explicit limit above max clamps to 200 and flags truncation", outgoing: codemodel.RelationshipsMaxLimit + 5, incoming: 4,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS","limit":500}`,
			wantLimit:     codemodel.RelationshipsMaxLimit,
			wantOffset:    0,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: false,
			wantOutgoingLen: codemodel.RelationshipsMaxLimit, wantIncomingN: 4,
			wantNextOffset: float64(codemodel.RelationshipsMaxLimit),
		},
		{
			name: "offset pages deterministically with next_offset", outgoing: 60, incoming: 40,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS","limit":20,"offset":30}`,
			wantLimit:     20,
			wantOffset:    30,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: false,
			wantOutgoingLen: 20, wantIncomingN: 10,
			wantNextOffset: float64(50),
		},
		{
			name: "backend 500-row ceiling preserves outgoing_truncated on tail page", outgoing: relationships.FetchLimit, incoming: 2,
			body:          `{"entity_id":"fn:hub","relationship_type":"CALLS","limit":200,"offset":400}`,
			wantLimit:     codemodel.RelationshipsMaxLimit,
			wantOffset:    400,
			wantTruncated: true,
			wantOutgoing:  true, wantIncoming: false,
			wantOutgoingLen: relationships.RowLimit - 400, wantIncomingN: 0,
			wantNextOffset: float64(relationships.RowLimit),
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handler := &CodeHandler{
				Neo4j:        truncationFlagsGraph(tt.outgoing, tt.incoming),
				GraphBackend: GraphBackendNornicDB,
				Profile:      ProfileLocalAuthoritative,
			}
			resp := postRelationships(t, handler, tt.body)
			requireTruncationFlags(t, resp, tt.wantOutgoing, tt.wantIncoming)
			if got, ok := resp["truncated"].(bool); !ok || got != tt.wantTruncated {
				t.Fatalf("truncated = %#v, want %v", resp["truncated"], tt.wantTruncated)
			}
			if got := int(resp["limit"].(float64)); got != tt.wantLimit {
				t.Fatalf("limit = %d, want %d", got, tt.wantLimit)
			}
			if got := int(resp["offset"].(float64)); got != tt.wantOffset {
				t.Fatalf("offset = %d, want %d", got, tt.wantOffset)
			}
			if got := resp["next_offset"]; got != tt.wantNextOffset {
				t.Fatalf("next_offset = %#v, want %#v", got, tt.wantNextOffset)
			}
			if got := len(resp["outgoing"].([]any)); got != tt.wantOutgoingLen {
				t.Fatalf("len(outgoing) = %d, want %d", got, tt.wantOutgoingLen)
			}
			if got := len(resp["incoming"].([]any)); got != tt.wantIncomingN {
				t.Fatalf("len(incoming) = %d, want %d", got, tt.wantIncomingN)
			}
		})
	}
}

// TestHandleRelationshipsNeo4jReturnsCompleteTruncationFlags pins the Neo4j
// branch: when returned neighbours fit within the page limit, both direction
// flags and truncated are present and false.
func TestHandleRelationshipsNeo4jReturnsCompleteTruncationFlags(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{
		Neo4j: fakeGraphReader{
			runSingle: func(context.Context, string, map[string]any) (map[string]any, error) {
				return map[string]any{
					"id": "fn:hub", "name": "hub", "labels": []any{"Function"},
					"file_path": "hub.go", "repo_id": "repo-1", "repo_name": "repo-1",
					"outgoing": []any{map[string]any{"type": "CALLS", "target_id": "fn:a", "target_name": "a"}},
					"incoming": []any{},
				}, nil
			},
		},
		GraphBackend: GraphBackendNeo4j,
		Profile:      ProfileLocalAuthoritative,
	}
	resp := postRelationships(t, handler, `{"entity_id":"fn:hub"}`)
	requireTruncationFlags(t, resp, false, false)
	if got, ok := resp["truncated"].(bool); !ok || got {
		t.Fatalf("truncated = %#v, want false", resp["truncated"])
	}
	if resp["next_offset"] != nil {
		t.Fatalf("next_offset = %#v, want nil", resp["next_offset"])
	}
}

// TestHandleRelationshipsTransitiveReturnsCompleteTruncationFlags pins the
// transitive walk when reached neighbours fit within the page limit: both
// flags and truncated are present and false.
func TestHandleRelationshipsTransitiveReturnsCompleteTruncationFlags(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{
		Neo4j:        truncationFlagsGraph(2, 2),
		GraphBackend: GraphBackendNornicDB,
		Profile:      ProfileLocalAuthoritative,
	}
	resp := postRelationships(t, handler, `{"entity_id":"fn:hub","relationship_type":"CALLS","direction":"outgoing","transitive":true}`)
	requireTruncationFlags(t, resp, false, false)
	if got, ok := resp["truncated"].(bool); !ok || got {
		t.Fatalf("truncated = %#v, want false", resp["truncated"])
	}
}
