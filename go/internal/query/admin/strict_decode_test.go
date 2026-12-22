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
			name:    "skip mutation",
			path:    "/api/v0/admin/skip",
			valid:   `{"repository_id":"r1"}`,
			typo:    `{"repository_id":"r1","repository_d":"x"}`,
			unknown: "repository_d",
		},
		{
			name:    "backfill mutation",
			path:    "/api/v0/admin/backfill",
			valid:   `{"scope_id":"s1","generation_id":"g1"}`,
			typo:    `{"scope_id":"s1","generation_id":"g1","generation_d":"x"}`,
			unknown: "generation_d",
		},
		{
			name:    "replay mutation",
			path:    "/api/v0/admin/replay",
			valid:   `{"scope_id":"s1","reason":"safe","idempotency_key":"k1"}`,
			typo:    `{"scope_id":"s1","reason":"safe","idempotency_key":"k1","reasn":"x"}`,
			unknown: "reasn",
		},
		{
			name:    "replay-events query",
			path:    "/api/v0/admin/replay-events/query",
			valid:   `{"scope_id":"s1","limit":5}`,
			typo:    `{"scope_id":"s1","limit":5,"limt":5}`,
			unknown: "limt",
		},
		{
			name:    "refinalize mutation",
			path:    "/api/v0/admin/refinalize",
			valid:   `{"scope_ids":["s1"]}`,
			typo:    `{"scope_ids":["s1"],"scope_id":"x"}`,
			unknown: "scope_id",
		},
		{
			name:    "recover-generations mutation",
			path:    "/api/v0/admin/recover-generations",
			valid:   `{"scope_ids":["s1"],"reason":"safe","idempotency_key":"k1"}`,
			typo:    `{"scope_ids":["s1"],"reason":"safe","idempotency_key":"k1","all_scope":true}`,
			unknown: "all_scope",
		},
		{
			name:    "workflow-retire-unclaimed mutation",
			path:    "/api/v0/admin/workflow-retire-unclaimed",
			valid:   `{"collector_kind":"git","collector_instance_id":"i1"}`,
			typo:    `{"collector_kind":"git","collector_instance_id":"i1","collector_instane_id":"x"}`,
			unknown: "collector_instane_id",
		},
		{
			name:    "nvd-baseline-trip close mutation",
			path:    "/api/v0/admin/nvd-baseline-trip/close",
			valid:   `{"baseline_run_id":"run-1","reason":"safe","actor":"alice"}`,
			typo:    `{"baseline_run_id":"run-1","reason":"safe","actor":"alice","baseline_run_d":"x"}`,
			unknown: "baseline_run_d",
		},
		{
			name:    "nvd-baseline pause mutation",
			path:    "/api/v0/admin/nvd-baseline/pause",
			valid:   `{"baseline_run_id":"run-1","reason":"soak","actor":"alice"}`,
			typo:    `{"baseline_run_id":"run-1","reason":"soak","actor":"alice","baseline_run_d":"x"}`,
			unknown: "baseline_run_d",
		},
		{
			name:    "nvd-baseline resume mutation",
			path:    "/api/v0/admin/nvd-baseline/resume",
			valid:   `{"baseline_run_id":"run-1","reason":"recovered","actor":"alice"}`,
			typo:    `{"baseline_run_id":"run-1","reason":"recovered","actor":"alice","actr":"x"}`,
			unknown: "actr",
		},
		{
			name:    "input-invalid-facts query",
			path:    "/api/v0/admin/input-invalid-facts/query",
			valid:   `{"scope_id":"s1","generation_id":"g1","limit":5,"timeout_ms":5000}`,
			typo:    `{"scope_id":"s1","generation_id":"g1","limit":5,"timeout_ms":5000,"fact_knd":"x"}`,
			unknown: "fact_knd",
		},
		{
			name:    "changed-since poisoned-links query",
			path:    "/api/v0/admin/changed-since/poisoned-links/query",
			valid:   `{"limit":5,"timeout_ms":5000}`,
			typo:    `{"limit":5,"timeout_ms":5000,"statu":"x"}`,
			unknown: "statu",
		},
		{
			name:    "reindex mutation",
			path:    "/api/v0/admin/reindex",
			valid:   `{"scope":"workspace","ingester":"repository"}`,
			typo:    `{"scope":"workspace","ingester":"repository","path":"x"}`,
			unknown: "path",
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
			h := &Handler{
				Store: &controlAndTripAdminStore{
					tripAdminStore: &tripAdminStore{stubAdminStore: &stubAdminStore{backfillRow: &BackfillRequest{}}, latch: newFakeNVDBaselineTripLatchStore()},
					controls:       newFakeNVDBaselineControlStore(),
				},
				Recovery: &stubRecoveryHandler{},
			}
			mux := newAdminMux(h)

			w := postRaw(mux, tc.path, tc.typo)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("unknown field: status = %d, want %d; body: %s", w.Code, http.StatusBadRequest, w.Body.String())
			}
			if got := decodeBody(t, w); !strings.Contains(got["detail"].(string), tc.unknown) {
				t.Fatalf("unknown field: detail %q does not name %q", got["detail"], tc.unknown)
			}

			w = postRaw(mux, tc.path, tc.valid)
			if len(tc.validCodes) == 0 {
				// No pinned downstream status: the valid body must decode,
				// i.e. never answer the unknown-field 400.
				if w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "unknown field") {
					t.Fatalf("valid body rejected as unknown field: %s", w.Body.String())
				}
				return
			}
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
