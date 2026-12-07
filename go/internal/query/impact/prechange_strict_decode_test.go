// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestPreChangeStrictDecodeRejectsUnknownField proves the custom
// UnmarshalJSON on preChangeImpactRequest cannot bypass strict decoding
// (#11766 review): both routes sharing the type 400 naming the field.
func TestPreChangeStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/api/v0/impact/pre-change", "/api/v0/impact/developer-change-plan"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
			rec := serveImpactRequest(t, handler, path, `{"repo_id":"repo-1","changed_path":["a.go"]}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "changed_path") {
				t.Fatalf("body does not name unknown field: %s", rec.Body.String())
			}
		})
	}
}
