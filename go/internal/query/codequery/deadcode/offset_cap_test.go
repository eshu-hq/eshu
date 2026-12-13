// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadcode_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/deadcode"
	"github.com/eshu-hq/eshu/go/internal/query/codeshaping"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// TestDeadCodeMaxOffsetMatchesCandidateScanCeiling is the #12746 review
// P2-2 regression: the candidate scan never reads more than
// DeadCodeCandidateScanLimit rows (2500 at the per-label cap), so an offset
// at or past that ceiling can never return a row. The offset bound stops one
// row short of it, matching the scan.
func TestDeadCodeMaxOffsetMatchesCandidateScanCeiling(t *testing.T) {
	t.Parallel()
	ceiling := codeshaping.DeadCodeCandidateScanLimit(deadcode.DeadCodeMaxLimit)
	if got, want := deadcode.DeadCodeMaxOffset, ceiling-1; got != want {
		t.Fatalf("DeadCodeMaxOffset = %d, want scan ceiling %d - 1", got, ceiling)
	}
}

// TestDeadCodeOffsetPastScanCeilingRejected pins the 400 on both scan routes
// for an offset the candidate scan can never reach, before any graph read.
func TestDeadCodeOffsetPastScanCeilingRejected(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/api/v0/code/dead-code", "/api/v0/code/dead-code/cross-repo"} {
		handler := &codequery.CodeHandler{
			Profile: querycontract.ProfileLocalAuthoritative,
			Neo4j: graph.FakeGraphReader{RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
				t.Errorf("%s: graph read for a rejected offset", path)
				return nil, nil
			}},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)
		body := fmt.Sprintf(`{"repo_id":"payments","offset":%d}`, deadcode.DeadCodeMaxOffset+1)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "offset must be <= 2499") {
			t.Fatalf("%s status = %d body=%s, want 400 offset bound 2499", path, w.Code, w.Body.String())
		}
	}
}
