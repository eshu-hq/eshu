// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRoutesRejectExplicitZeroLimit proves an explicit JSON "limit": 0 is a
// 400 naming the minimum on every JSON POST route here whose OpenAPI request
// body declares limit minimum: 1, rather than being read as an omitted limit.
func TestRoutesRejectExplicitZeroLimit(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	(&ContentHandler{}).Mount(mux)
	for _, route := range []string{
		"/api/v0/content/entities/search",
		"/api/v0/content/files/search",
	} {
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(`{"limit":0}`))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "limit must be >= 1") {
			t.Errorf("%s: status = %d body = %s, want 400 limit must be >= 1", route, w.Code, w.Body.String())
		}
	}
}
