// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// codeRoutesWithPositiveLimit are the code JSON POST routes whose OpenAPI
// request body declares limit minimum: 1.
var codeRoutesWithPositiveLimit = []string{
	"/api/v0/code/cypher",
	"/api/v0/code/visualize",
	"/api/v0/code/symbols/search",
	"/api/v0/code/topics/investigate",
	"/api/v0/code/structure/inventory",
	"/api/v0/code/security/secrets/investigate",
	"/api/v0/code/relationships/story",
	"/api/v0/code/dead-code",
	"/api/v0/code/dead-code/cross-repo",
	"/api/v0/code/dead-code/investigate",
	"/api/v0/code/divergence/findings",
	"/api/v0/code/divergence/report",
	"/api/v0/code/call-chain/compare",
}

// TestCodeRoutesRejectExplicitZeroLimit proves an explicit JSON "limit": 0
// is a 400 naming the minimum on every code route that declares one, rather
// than being read as an omitted limit.
func TestCodeRoutesRejectExplicitZeroLimit(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{Neo4j: fakeGraphReader{}, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	for _, route := range codeRoutesWithPositiveLimit {
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(`{"limit":0}`))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "limit must be >= 1") {
			t.Errorf("%s: status = %d body = %s, want 400 limit must be >= 1", route, w.Code, w.Body.String())
		}
	}
}
