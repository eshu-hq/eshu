// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// workloadPageReader serves total workloads ordered by id and honours the
// requested $limit, the way the bounded graph read does.
func workloadPageReader(t *testing.T, total int, seenLimits *[]any) graph.FakeGraphReader {
	t.Helper()
	return graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "MATCH (repo:Repository) WHERE repo.id IN $repo_ids"):
			return []map[string]any{{"repo_id": "repo-team-a", "repo_name": "payments"}}, nil
		case strings.Contains(cypher, "MATCH (w:Workload)<-[:DEFINES]-(repo:Repository)"):
			return []map[string]any{}, nil
		case strings.Contains(cypher, "MATCH (w:Workload)"):
			*seenLimits = append(*seenLimits, params["limit"])
			limit, _ := params["limit"].(int)
			rows := make([]map[string]any, 0, total)
			for i := 1; i <= total && len(rows) < limit; i++ {
				rows = append(rows, map[string]any{
					"id": fmt.Sprintf("workload:api-%02d", i), "labels": []any{"Workload"},
					"name": "api", "repo_id": "repo-team-a",
				})
			}
			return rows, nil
		default:
			t.Errorf("unexpected workload resolver query:\n%s", cypher)
			return nil, nil
		}
	}}
}

func resolveWorkloadPage(t *testing.T, handler *Handler, offset int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve",
		bytes.NewBufferString(fmt.Sprintf(`{"name":"api","type":"workload","limit":2,"offset":%d}`, offset)))
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "tenant-a", WorkspaceID: "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	handler.ResolveEntity(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("offset %d status = %d body=%s", offset, rec.Code, rec.Body.String())
	}
	return testutil.DecodeResponseBody(t, rec)
}

func entityIDs(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, _ := body["entities"].([]any)
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		ids = append(ids, item.(map[string]any)["id"].(string))
	}
	return ids
}

// TestResolveEntityWorkloadOffsetPagesThroughWindow is the #12746 regression:
// a sub-resolver fetched only limit+1 rows and then skipped offset of them, so
// page 2 came back short and claimed no more rows.
func TestResolveEntityWorkloadOffsetPagesThroughWindow(t *testing.T) {
	t.Parallel()
	var seenLimits []any
	handler := &Handler{Neo4j: workloadPageReader(t, 5, &seenLimits), Profile: querycontract.ProfileLocalAuthoritative}

	var all []string
	offset := 0
	for page := 0; page < 4; page++ {
		body := resolveWorkloadPage(t, handler, offset)
		ids := entityIDs(t, body)
		all = append(all, ids...)
		next, ok := body["next_offset"].(float64)
		if !ok {
			if body["truncated"] != false {
				t.Fatalf("terminal page truncated = %#v, want false", body["truncated"])
			}
			break
		}
		if int(next) != offset+len(ids) {
			t.Fatalf("next_offset = %v, want %d", next, offset+len(ids))
		}
		offset = int(next)
	}
	want := "workload:api-01,workload:api-02,workload:api-03,workload:api-04,workload:api-05"
	if got := strings.Join(all, ","); got != want {
		t.Fatalf("paged ids = %s, want %s (seen limits %v)", got, want, seenLimits)
	}
}

func TestResolveEntityOffsetBoundsRejected(t *testing.T) {
	t.Parallel()
	for _, offset := range []string{"-1", "10001", "9223372036854775807"} {
		handler := &Handler{Neo4j: graph.FakeGraphReader{RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			t.Error("graph must not be read for a rejected offset")
			return nil, nil
		}}, Profile: querycontract.ProfileLocalAuthoritative}
		req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve",
			bytes.NewBufferString(`{"name":"api","type":"workload","offset":`+offset+`}`))
		rec := httptest.NewRecorder()
		handler.ResolveEntity(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("offset %s status = %d, want 400 body=%s", offset, rec.Code, rec.Body.String())
		}
	}
}
