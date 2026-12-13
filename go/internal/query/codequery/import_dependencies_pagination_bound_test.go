// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
)

// TestPackageImportsTotalNeverAddsRawRowOffset proves package_imports reports
// a total in unique modules: offset counts raw import-edge rows, so a later
// page whose rows all name one module never claims more modules than that.
func TestPackageImportsTotalNeverAddsRawRowOffset(t *testing.T) {
	t.Parallel()

	handler := &CodeHandler{
		Neo4j: fakeGraphReader{
			run: func(context.Context, string, map[string]any) ([]map[string]any, error) {
				// Every raw edge names the same module: one unique module exists.
				row := map[string]any{"repo_id": "repo-1", "target_module": "alpha", "language": "python"}
				return []map[string]any{row, row, row}, nil
			},
		},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, tc := range []struct {
		body      string
		wantTotal int
		wantExact bool
	}{
		{body: `{"query_type":"package_imports","repo_id":"repo-1","limit":2,"offset":10}`, wantTotal: 1},
		{body: `{"query_type":"package_imports","repo_id":"repo-1","limit":5,"offset":10}`, wantTotal: 1},
		{body: `{"query_type":"package_imports","repo_id":"repo-1","limit":5}`, wantTotal: 1, wantExact: true},
		{body: `{"query_type":"imports_by_file","repo_id":"repo-1","source_file":"a.py","limit":2,"offset":10}`, wantTotal: 13},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v0/code/imports/investigate", bytes.NewBufferString(tc.body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", tc.body, w.Code, w.Body.String())
		}
		var resp struct {
			Pagination pagination.Metadata `json:"pagination"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: decode: %v", tc.body, err)
		}
		pg := resp.Pagination
		if pg.TotalCount != tc.wantTotal {
			t.Errorf("%s: total_count = %d, want %d", tc.body, pg.TotalCount, tc.wantTotal)
		}
		if (pg.TotalCountAccuracy == pagination.AccuracyExact) != tc.wantExact {
			t.Errorf("%s: accuracy = %s, want exact=%v", tc.body, pg.TotalCountAccuracy, tc.wantExact)
		}
	}
}
