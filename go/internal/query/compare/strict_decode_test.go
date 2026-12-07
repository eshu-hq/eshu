// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compare

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestCompareStrictDecodeRejectsUnknownField proves readCompareJSON is
// strict (#11766 review): an unknown field is 400 naming the field.
func TestCompareStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()
	handler := &Handler{Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/compare/environments",
		strings.NewReader(`{"workload_id":"workload:svc","left":"qa","right":"prod","limt":5}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "limt") {
		t.Fatalf("body does not name unknown field: %s", rec.Body.String())
	}
}
