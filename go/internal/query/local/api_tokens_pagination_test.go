// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type pagedFakeTokenStore struct {
	fakeStore
	tokens    []IdentityAPITokenListItem
	gotLimit  int
	gotOffset int
}

func (s *pagedFakeTokenStore) ListAPITokensBySubjectPage(_ context.Context, _ string, _ time.Time, limit, offset int) ([]IdentityAPITokenListItem, error) {
	s.gotLimit, s.gotOffset = limit, offset
	start := min(max(offset, 0), len(s.tokens))
	end := min(start+max(limit, 0), len(s.tokens))
	return s.tokens[start:end], nil
}

func TestListAPITokensPaginationAndValidation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	store := &pagedFakeTokenStore{
		tokens: []IdentityAPITokenListItem{
			{TokenID: "tok-1", TokenClass: "personal", IssuedAt: now},
			{TokenID: "tok-2", TokenClass: "personal", IssuedAt: now.Add(-time.Minute)},
			{TokenID: "tok-3", TokenClass: "personal", IssuedAt: now.Add(-2 * time.Minute)},
		},
	}
	handler := &IdentityHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, bad := range []string{"?limit=0", "?limit=501", "?offset=-1", "?limit=abc"} {
		req := allScopeContext(httptest.NewRequest(http.MethodGet, "/api/v0/auth/local/api-tokens"+bad, nil))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, rec.Code)
		}
	}

	req := allScopeContext(httptest.NewRequest(http.MethodGet, "/api/v0/auth/local/api-tokens?limit=2&offset=0", nil))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.gotLimit != 3 || store.gotOffset != 0 {
		t.Fatalf("store called with limit=%d offset=%d, want 3, 0", store.gotLimit, store.gotOffset)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["truncated"] != true || payload["next_offset"] != float64(2) || payload["count"] != float64(2) {
		t.Fatalf("unexpected page payload: %#v", payload)
	}
	pg, ok := payload["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["has_more"] != true {
		t.Fatalf("unexpected pagination: %#v", payload["pagination"])
	}
}
