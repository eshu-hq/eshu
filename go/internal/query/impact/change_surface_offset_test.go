// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// offsetChangeSurfaceGraph serves one resolved Workload anchor and a depth-1
// outgoing traversal of five CloudResource rows ordered by name, honoring the
// per-statement $limit the way the backend does. Deeper statements are empty.
func offsetChangeSurfaceGraph() *recordingChangeSurfaceGraph {
	impacted := make([]map[string]any, 0, 5)
	for _, suffix := range []string{"a", "b", "c", "d", "e"} {
		impacted = append(impacted, map[string]any{
			"id":     "cloud:impact-" + suffix,
			"name":   "impact-" + suffix,
			"labels": []any{"CloudResource"},
			"depth":  int64(1),
			"rels":   []any{map[string]any{"type": "USES", "properties": map[string]any{}}},
		})
	}
	return &recordingChangeSurfaceGraph{runFunc: func(cypher string, params map[string]any) ([]map[string]any, error) {
		if !strings.Contains(cypher, "relationships(path)") {
			return []map[string]any{{"id": "workload:orders-api", "name": "orders-api", "labels": []any{"Workload"}, "repo_id": "repo-api"}}, nil
		}
		if !strings.Contains(cypher, "*1..1]") {
			return nil, nil
		}
		limit, _ := params["limit"].(int)
		if limit > len(impacted) {
			limit = len(impacted)
		}
		return impacted[:limit], nil
	}}
}

func postImpactRoute(t *testing.T, handler *Handler, path, body string) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("%s status = %d, want %d body=%s", path, got, want, w.Body.String())
	}
	envelope := decodePreChangeEnvelope(t, w)
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("%s data type = %T, want map[string]any", path, envelope.Data)
	}
	return data
}

func impactRowIDs(t *testing.T, rows any) []string {
	t.Helper()
	list, ok := rows.([]any)
	if !ok {
		t.Fatalf("impact rows type = %T, want []any", rows)
	}
	ids := make([]string, 0, len(list))
	for _, row := range list {
		ids = append(ids, fmt.Sprint(row.(map[string]any)["id"]))
	}
	return ids
}

// assertImpactPagination checks the legacy next_offset echo and the canonical
// offset-mode pagination block an impact page emits.
func assertImpactPagination(t *testing.T, data map[string]any, wantReturned int, wantHasMore bool, wantNext any) {
	t.Helper()
	if got := data["next_offset"]; fmt.Sprint(got) != fmt.Sprint(wantNext) {
		t.Fatalf("next_offset = %#v, want %#v", got, wantNext)
	}
	page, ok := data["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("pagination = %#v, want canonical pagination block", data["pagination"])
	}
	if got := page["mode"]; got != "offset" {
		t.Fatalf("pagination.mode = %#v, want offset", got)
	}
	if got := page["has_more"]; got != wantHasMore {
		t.Fatalf("pagination.has_more = %#v, want %v", got, wantHasMore)
	}
	if got, want := page["returned"], float64(wantReturned); got != want {
		t.Fatalf("pagination.returned = %#v, want %v", got, want)
	}
	nextArgs, _ := page["next_args"].(map[string]any)
	if wantHasMore {
		if got := nextArgs["offset"]; fmt.Sprint(got) != fmt.Sprint(wantNext) {
			t.Fatalf("pagination.next_args.offset = %#v, want %#v", got, wantNext)
		}
	} else if nextArgs != nil {
		t.Fatalf("pagination.next_args = %#v, want omitted on the last page", nextArgs)
	}
}

func assertImpactOffsetPage(t *testing.T, data map[string]any, wantIDs []string, wantHasMore bool, wantNext any) {
	t.Helper()
	if got := impactRowIDs(t, data["direct_impact"]); strings.Join(got, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("direct_impact ids = %v, want %v", got, wantIDs)
	}
	assertImpactPagination(t, data, len(wantIDs), wantHasMore, wantNext)
}

// TestChangeSurfaceRoutesApplyOffset is the #12741 regression: the three
// change-surface routes validated and echoed offset but never applied it, so
// offset=2 returned page one. Each route must now return the second page,
// over-read offset+limit+1 rows, and emit continuation metadata.
func TestChangeSurfaceRoutesApplyOffset(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"/api/v0/impact/change-surface/investigate",
		"/api/v0/impact/pre-change",
		"/api/v0/impact/developer-change-plan",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			graph := offsetChangeSurfaceGraph()
			handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			data := postImpactRoute(t, handler, path, `{"service_name":"orders-api","limit":2,"offset":2}`)
			assertImpactOffsetPage(t, data, []string{"cloud:impact-c", "cloud:impact-d"}, true, 4)
			if got, want := data["offset"], float64(2); got != want {
				t.Fatalf("offset = %#v, want %v", got, want)
			}
			for _, call := range graph.runCalls {
				if strings.Contains(call.cypher, "*1..1]") {
					if got, want := call.params["limit"], 5; got != want {
						t.Fatalf("depth-1 traversal limit = %#v, want offset+limit+1 = %v", got, want)
					}
				}
			}

			last := postImpactRoute(t, &Handler{Neo4j: offsetChangeSurfaceGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path, `{"service_name":"orders-api","limit":2,"offset":4}`)
			assertImpactOffsetPage(t, last, []string{"cloud:impact-e"}, false, nil)

			past := postImpactRoute(t, &Handler{Neo4j: offsetChangeSurfaceGraph(), Profile: querycontract.ProfileLocalAuthoritative}, path, `{"service_name":"orders-api","limit":2,"offset":8}`)
			assertImpactOffsetPage(t, past, []string{}, false, nil)
		})
	}
}

// TestChangeSurfaceOffsetPagesAreDisjointAndCoverEveryRow walks every page of
// the investigate route and proves deterministic ordering across pages: no row
// repeats, none is skipped, and the walk ends with has_more=false.
func TestChangeSurfaceOffsetPagesAreDisjointAndCoverEveryRow(t *testing.T) {
	t.Parallel()

	seen := []string{}
	offset := 0
	for range 5 {
		handler := &Handler{Neo4j: offsetChangeSurfaceGraph(), Profile: querycontract.ProfileLocalAuthoritative}
		data := postImpactRoute(t, handler, "/api/v0/impact/change-surface/investigate",
			fmt.Sprintf(`{"service_name":"orders-api","limit":2,"offset":%d}`, offset))
		seen = append(seen, impactRowIDs(t, data["direct_impact"])...)
		page := data["pagination"].(map[string]any)
		if page["has_more"] != true {
			break
		}
		offset = int(page["next_args"].(map[string]any)["offset"].(float64))
	}
	want := "cloud:impact-a,cloud:impact-b,cloud:impact-c,cloud:impact-d,cloud:impact-e"
	if got := strings.Join(seen, ","); got != want {
		t.Fatalf("paged ids = %s, want %s", got, want)
	}
}
