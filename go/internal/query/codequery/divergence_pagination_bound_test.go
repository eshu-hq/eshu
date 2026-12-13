// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestCodeHandlerDivergenceFindingsTotalNeverExceedsFindings proves the
// pagination total is a true lower bound in findings: the offset counts
// fingerprint groups, some fully suppressed, so it is never added to the
// finding count. suppressionPagingStore yields exactly two findings.
func TestCodeHandlerDivergenceFindingsTotalNeverExceedsFindings(t *testing.T) {
	t.Parallel()

	const trueFindings = 2
	handler := &CodeHandler{Content: suppressionPagingStore{}, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	for _, body := range []string{
		`{"repo_id":"repo-x","limit":1,"offset":0}`,
		`{"repo_id":"repo-x","limit":1,"offset":1}`,
		`{"repo_id":"repo-x","limit":1,"offset":2}`,
		`{"repo_id":"repo-x","limit":10,"offset":0}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v0/code/divergence/findings", bytes.NewBufferString(body))
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", body, w.Code, w.Body.String())
		}
		var envelope struct {
			Data struct {
				Offset     int                 `json:"offset"`
				Truncated  bool                `json:"truncated"`
				Pagination pagination.Metadata `json:"pagination"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s: decode: %v", body, err)
		}
		pg := envelope.Data.Pagination
		if pg.TotalCount > trueFindings {
			t.Errorf("%s: total_count = %d exceeds the %d true findings", body, pg.TotalCount, trueFindings)
		}
		wantExact := envelope.Data.Offset == 0 && !envelope.Data.Truncated
		if (pg.TotalCountAccuracy == pagination.AccuracyExact) != wantExact {
			t.Errorf("%s: accuracy = %s, want exact only on a complete first page", body, pg.TotalCountAccuracy)
		}
	}
}
