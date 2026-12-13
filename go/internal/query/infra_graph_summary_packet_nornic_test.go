// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

func TestGraphSummaryHotEntitiesUsesExactBoundedCallEdgePass(t *testing.T) {
	t.Parallel()

	reader := &graphSummaryRecordingReader{
		multi: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if !strings.Contains(cypher, "MATCH (source:Function {repo_id: $repo_id})-[call:CALLS]->(target:Function {repo_id: $repo_id})") {
				t.Fatalf("hot-entity query = %q, want the NornicDB-safe single CALLS edge pass", cypher)
			}
			if got, want := params["repo_id"], "repository:r_dart"; got != want {
				t.Fatalf("repo_id = %#v, want %#v", got, want)
			}
			if got, want := params["edge_scan_limit"], codequery.CallGraphMetricsEdgeScanLimit+1; got != want {
				t.Fatalf("edge_scan_limit = %#v, want %#v", got, want)
			}
			return []map[string]any{
				callGraphMetricEdgeRow("fn-ping", "calls.dart", "dart", "mutualPing", 48, "fn-pong", "calls.dart", "dart", "mutualPong", 52),
				callGraphMetricEdgeRow("fn-pong", "calls.dart", "dart", "mutualPong", 52, "fn-ping", "calls.dart", "dart", "mutualPing", 48),
			}, nil
		},
	}

	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	rows, truncated, err := handler.graphSummaryHotEntities(context.Background(), "repository:r_dart", 10)
	if err != nil {
		t.Fatalf("graphSummaryHotEntities() error = %v, want nil", err)
	}
	if truncated {
		t.Fatal("graphSummaryHotEntities() truncated = true, want false")
	}
	if got, want := len(rows), 2; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	first := rows[0]
	if got, want := StringVal(first, "function_name"), "mutualPing"; got != want {
		t.Fatalf("function_name = %q, want %q", got, want)
	}
	for field, want := range map[string]int{
		"incoming_calls": 1,
		"outgoing_calls": 1,
		"total_degree":   2,
	} {
		if got := IntVal(first, field); got != want {
			t.Fatalf("%s = %d, want %d", field, got, want)
		}
	}
}

func TestGraphSummaryHotEntitiesFailsClosedAtEdgeScanSentinel(t *testing.T) {
	t.Parallel()

	reader := &graphSummaryRecordingReader{
		multi: func(_ string, _ map[string]any) ([]map[string]any, error) {
			return make([]map[string]any, codequery.CallGraphMetricsEdgeScanLimit+1), nil
		},
	}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}

	_, _, err := handler.graphSummaryHotEntities(context.Background(), "repository:r_large", 10)
	if !errors.Is(err, errGraphSummaryScopeTooBroad) {
		t.Fatalf("graphSummaryHotEntities() error = %v, want errGraphSummaryScopeTooBroad", err)
	}
}

func TestGraphSummaryPacketNonNeo4j200Plus1CeilingPreservesTruncationAndWithholdsNextOffset(t *testing.T) {
	t.Parallel()

	edges := make([]map[string]any, 0, 220)
	for i := 1; i <= 220; i++ {
		targetID := fmt.Sprintf("fn-%03d", i)
		edges = append(edges, callGraphMetricEdgeRow(
			"fn-000", "hub.go", "go", "Hub", 1,
			targetID, "leaf.go", "go", targetID, i,
		))
	}
	reader := &graphSummaryRecordingReader{
		single: func(_ string, _ map[string]any) (map[string]any, error) {
			return map[string]any{"count": int64(0)}, nil
		},
		multi: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "[call:CALLS]") {
				return edges, nil
			}
			return nil, nil
		},
	}
	handler := &InfraHandler{Profile: ProfileProduction, Neo4j: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/ecosystem/graph-summary", strings.NewReader(`{"repo_id":"repo-1","offset":150,"limit":100}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200; body=%s", w.Code, w.Body.String())
	}
	data := decodeGraphSummaryData(t, w.Body.Bytes())
	if data["count"] != float64(50) {
		t.Fatalf("count=%v, want 50 (capped at 200-row raw fetch ceiling)", data["count"])
	}
	if data["truncated"] != true || data["hot_entities_truncated"] != true {
		t.Fatalf("expected truncated=true and hot_entities_truncated=true at 200+1 cap, got %#v", data)
	}
	if _, hasNext := data["next_offset"]; hasNext {
		t.Fatalf("expected next_offset withheld at 200-row raw fetch ceiling, got %v", data["next_offset"])
	}
	pm, ok := data["pagination"].(map[string]any)
	if !ok || pm["has_more"] != true {
		t.Fatalf("expected pagination.has_more=true, got %#v", data["pagination"])
	}
	if _, hasNextArgs := pm["next_args"]; hasNextArgs {
		t.Fatalf("expected pagination.next_args withheld at 200-row raw fetch ceiling, got %#v", pm["next_args"])
	}

	reqPastCap := httptest.NewRequest(http.MethodPost, "/api/v0/ecosystem/graph-summary", strings.NewReader(`{"repo_id":"repo-1","offset":205,"limit":50}`))
	reqPastCap.Header.Set("Content-Type", "application/json")
	wPast := httptest.NewRecorder()
	mux.ServeHTTP(wPast, reqPastCap)
	if wPast.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200; body=%s", wPast.Code, wPast.Body.String())
	}
	dataPast := decodeGraphSummaryData(t, wPast.Body.Bytes())
	if dataPast["count"] != float64(0) || dataPast["truncated"] != true || dataPast["hot_entities_truncated"] != true {
		t.Fatalf("expected count=0 and truncated=true past 200-row raw fetch ceiling, got %#v", dataPast)
	}
	if _, hasNext := dataPast["next_offset"]; hasNext {
		t.Fatalf("expected next_offset withheld past 200-row raw fetch ceiling, got %v", dataPast["next_offset"])
	}
	pmPast := dataPast["pagination"].(map[string]any)
	if pmPast["has_more"] != true {
		t.Fatalf("expected pagination.has_more=true past 200-row raw fetch ceiling, got %#v", pmPast)
	}
	if _, hasNextArgs := pmPast["next_args"]; hasNextArgs {
		t.Fatalf("expected pagination.next_args withheld past 200-row raw fetch ceiling, got %#v", pmPast["next_args"])
	}
}
