// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postRaw posts a raw body string so malformed and trailing-data shapes can
// reach the decoder exactly as sent.
func postRaw(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// TestAdminStrictDecodeRejectsUnknownField proves every admin route family
// answers an unknown JSON field with 400 naming that field, while a valid
// body still decodes (Refs #11766).
func TestAdminStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		path       string
		valid      string
		typo       string
		unknown    string
		validCodes []int
	}{
		{
			name:       "dead-letter mutation",
			path:       "/api/v0/admin/dead-letter",
			valid:      `{"scope_id":"s1","limit":5}`,
			typo:       `{"scope_id":"s1","limit":5,"failure_clas":"x"}`,
			unknown:    "failure_clas",
			validCodes: []int{http.StatusOK},
		},
		{
			name:       "work-items query",
			path:       "/api/v0/admin/work-items/query",
			valid:      `{"scope_id":"s1","limit":5}`,
			typo:       `{"scope_id":"s1","limit":5,"limt":5}`,
			unknown:    "limt",
			validCodes: []int{http.StatusOK},
		},
		{
			name:       "reopen mutation",
			path:       "/api/v0/admin/reopen",
			valid:      `{"domain":"nope","scope_id":"s1","reason":"safe","idempotency_key":"k1"}`,
			typo:       `{"domain":"repo_dependency","scope_id":"s1","reason":"safe","idempotency_key":"k1","doman":"x"}`,
			unknown:    "doman",
			validCodes: []int{http.StatusUnprocessableEntity},
		},
		{
			name:       "decisions query",
			path:       "/api/v0/admin/decisions/query",
			valid:      `{"repository_id":"r1","source_run_id":"run1"}`,
			typo:       `{"repository_id":"r1","source_run_id":"run1","repository_d":"x"}`,
			unknown:    "repository_d",
			validCodes: []int{http.StatusOK},
		},
		{
			name:       "dead-letters query",
			path:       "/api/v0/admin/dead-letters/query",
			valid:      `{"limit":10,"timeout_ms":5000}`,
			typo:       `{"limit":10,"timeout_ms":5000,"failure_clas":"x"}`,
			unknown:    "failure_clas",
			validCodes: []int{http.StatusOK},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := &Handler{Store: &stubAdminStore{}}
			mux := newAdminMux(h)

			w := postRaw(mux, tc.path, tc.typo)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("unknown field: status = %d, want %d; body: %s", w.Code, http.StatusBadRequest, w.Body.String())
			}
			if got := decodeBody(t, w); !strings.Contains(got["detail"].(string), tc.unknown) {
				t.Fatalf("unknown field: detail %q does not name %q", got["detail"], tc.unknown)
			}

			w = postRaw(mux, tc.path, tc.valid)
			ok := false
			for _, code := range tc.validCodes {
				if w.Code == code {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("valid body: status = %d, want %v; body: %s", w.Code, tc.validCodes, w.Body.String())
			}
		})
	}
}

// TestAdminStrictDecodeRejectsTrailingData proves a second JSON value after
// the request object fails closed, mirroring the reindex precedent (#11766).
func TestAdminStrictDecodeRejectsTrailingData(t *testing.T) {
	t.Parallel()
	h := &Handler{Store: &stubAdminStore{}}
	mux := newAdminMux(h)

	w := postRaw(mux, "/api/v0/admin/dead-letter", `{"scope_id":"s1"} {}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("trailing data: status = %d, want %d; body: %s", w.Code, http.StatusBadRequest, w.Body.String())
	}
}

// TestAdminDecodeEmptyAndMalformedUnchanged pins the pre-existing closed
// behavior for empty and malformed bodies (#11766).
func TestAdminDecodeEmptyAndMalformedUnchanged(t *testing.T) {
	t.Parallel()
	h := &Handler{Store: &stubAdminStore{}}
	mux := newAdminMux(h)

	for _, body := range []string{"", "{oops"} {
		w := postRaw(mux, "/api/v0/admin/dead-letter", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want %d; body: %s", body, w.Code, http.StatusBadRequest, w.Body.String())
		}
		if got := decodeBody(t, w); got["detail"] == "" {
			t.Fatalf("body %q: want a non-empty detail", body)
		}
	}
}
