// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type dockerInstallEntityStore struct {
	querycontract.ContentStore
	rows []querycontract.EntityContent
}

func (s dockerInstallEntityStore) SearchDockerfileInstallEntities(_ context.Context, _ string, _ []string, _, _ string, _ int, _ string, limit int) ([]querycontract.EntityContent, error) {
	if len(s.rows) > limit {
		return s.rows[:limit], nil
	}
	return s.rows, nil
}

func TestSearchDockerfileInstallsReturnsPersistedEntities(t *testing.T) {
	store := dockerInstallEntityStore{rows: []querycontract.EntityContent{
		{EntityID: "e1", RepoID: "repo-a", RelativePath: "Dockerfile", EntityType: "DockerfileInstall", EntityName: "curl", StartLine: 2, Metadata: map[string]any{"manager": "apk", "category": "package", "stage": "runtime"}},
	}}
	handler := &ContentHandler{Content: store}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/content/dockerfile-installs/search", strings.NewReader(`{"package":"curl","limit":10}`))
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"entity_id":"e1"`) || !strings.Contains(res.Body.String(), `"manager":"apk"`) {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestDockerfileInstallSearchCursorStartLineInt4Bounds(t *testing.T) {
	t.Parallel()
	const (
		wantInvalidDetail  = "cursor requires basis, repo_id, relative_path, start_line and entity_id"
		wantOverflowDetail = "cursor start_line must be between 1 and 2147483647"
	)
	basis := dockerfileInstallCursorBasis("curl", nil)

	cases := []struct {
		name       string
		startLine  int64
		wantStatus int
		wantCalls  int
		wantDetail string
	}{
		{name: "zero_rejected", startLine: 0, wantStatus: http.StatusBadRequest, wantCalls: 0, wantDetail: wantInvalidDetail},
		{name: "negative_rejected", startLine: -1, wantStatus: http.StatusBadRequest, wantCalls: 0, wantDetail: wantInvalidDetail},
		{name: "one_accepted", startLine: 1, wantStatus: http.StatusOK, wantCalls: 1},
		{name: "max_int32_accepted", startLine: math.MaxInt32, wantStatus: http.StatusOK, wantCalls: 1},
		{name: "max_int32_plus_one_rejected", startLine: int64(math.MaxInt32) + 1, wantStatus: http.StatusBadRequest, wantCalls: 0, wantDetail: wantOverflowDetail},
		{name: "large_overflow_rejected", startLine: 4242424242, wantStatus: http.StatusBadRequest, wantCalls: 0, wantDetail: wantOverflowDetail},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &pagedDockerInstallStore{}
			mux := http.NewServeMux()
			(&ContentHandler{Content: store}).Mount(mux)

			body, err := json.Marshal(map[string]any{
				"package": "curl",
				"limit":   10,
				"cursor": map[string]any{
					"basis":         basis,
					"repo_id":       "repo-a",
					"relative_path": "Dockerfile",
					"start_line":    tc.startLine,
					"entity_id":     "e1",
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v0/content/dockerfile-installs/search", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("start_line=%d status=%d want=%d body=%s", tc.startLine, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if store.calls != tc.wantCalls {
				t.Fatalf("start_line=%d store calls=%d want=%d", tc.startLine, store.calls, tc.wantCalls)
			}
			if tc.wantStatus == http.StatusBadRequest {
				var errResp map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
					t.Fatalf("decode error response: %v; body=%s", err, rec.Body.String())
				}
				if errResp["error"] != http.StatusText(http.StatusBadRequest) || errResp["detail"] != tc.wantDetail {
					t.Fatalf("error body=%v, want error=%q detail=%q", errResp, http.StatusText(http.StatusBadRequest), tc.wantDetail)
				}
			}
		})
	}
}
