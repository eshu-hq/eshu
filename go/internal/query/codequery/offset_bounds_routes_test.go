// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery/chain"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/quality"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/routes"
)

// TestCodeRoutesRejectOutOfRangeOffsetBeforeAnyRead is the #12746 review
// P2-3 bounds sweep: every code route that gained offset paging answers 400
// for a negative offset and for one past its documented maximum, and reads no
// backend first. The bodies carry each route's required selectors so the
// offset check is what refuses them.
func TestCodeRoutesRejectOutOfRangeOffsetBeforeAnyRead(t *testing.T) {
	t.Parallel()
	routes := []struct {
		path string
		body string
		max  int
	}{
		{"/api/v0/code/flow/reaching-def", `"repo_id":"repo-1","language":"go","symbol":"handle"`, 10000},
		{"/api/v0/code/flow/taint-path", `"repo_id":"repo-1","language":"go","symbol":"handle"`, 10000},
		{"/api/v0/code/flow/cfg-summary", `"repo_id":"repo-1","language":"go","symbol":"handle"`, 10000},
		{"/api/v0/code/flow/pdg-summary", `"repo_id":"repo-1","language":"go","symbol":"handle"`, 10000},
		{"/api/v0/code/complexity", `"repo_id":"repo-1"`, complexityListMaxOffset},
		{"/api/v0/code/bundles", `"query":"lodash"`, searchBundlesMaxOffset},
		{"/api/v0/code/topics/investigate", `"topic":"repo sync"`, codeTopicMaxOffset},
		{"/api/v0/code/symbols/search", `"symbol":"renderApp"`, symbolSearchMaxOffset},
		{"/api/v0/code/cypher", `"cypher_query":"MATCH (n) RETURN n ORDER BY n.id"`, cypherMaxOffset},
		{"/api/v0/code/visualize", `"cypher_query":"MATCH (n) RETURN n ORDER BY n.id"`, cypherMaxOffset},
		{"/api/v0/code/call-chain/compare", `"repo_id":"repo-1","start":"a","end":"b"`, chain.MaxOffset},
		{"/api/v0/code/routes/callers", `"repo_id":"repo-1","method":"GET","path":"/x"`, routes.MaxOffset},
		{"/api/v0/code/divergence/report", `"repo_id":"repo-1"`, divergenceFindingsMaxOffset},
		{"/api/v0/code/quality/inspect", `"repo_id":"repo-1"`, quality.MaxOffset},
		{"/api/v0/code/relationships/story", `"repo_id":"repo-1","target":"handle"`, 10000},
	}
	for _, route := range routes {
		for _, offset := range []int{-1, route.max + 1} {
			t.Run(fmt.Sprintf("%s/%d", route.path, offset), func(t *testing.T) {
				t.Parallel()
				reads := 0
				handler := &CodeHandler{
					Neo4j: fakeGraphReader{run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
						reads++
						return nil, nil
					}},
					CodeFlow: &fakeCodeFlowStore{},
					Profile:  ProfileLocalAuthoritative,
				}
				mux := http.NewServeMux()
				handler.Mount(mux)
				body := fmt.Sprintf(`{%s,"offset":%d}`, route.body, offset)
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(body)))
				if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "offset") {
					t.Fatalf("status = %d body=%s, want 400 naming offset", w.Code, w.Body.String())
				}
				if reads != 0 {
					t.Fatalf("graph read %d times for a rejected offset", reads)
				}
			})
		}
	}
}
