// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestStrictDecodeRejectsUnknownField proves every apilib admin query answers
// an unknown JSON field with 400 naming that field, while a valid body still
// decodes (Refs #11766).
func TestStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()

	serve := map[string]func(string) *httptest.ResponseRecorder{
		"work-items query": func(body string) *httptest.ResponseRecorder {
			return serveWorkItems(t, body, &fakeWorkItemStore{}, nil)
		},
		"dead-letters query": func(body string) *httptest.ResponseRecorder {
			return serveDeadLetters(t, body, &fakeDeadLetterStore{}, nil)
		},
		"decisions query": func(body string) *httptest.ResponseRecorder {
			return serveDecisions(t, body, &fakeDecisionStore{}, nil)
		},
		"replay-events query": func(body string) *httptest.ResponseRecorder {
			return serveReplayEvents(t, body, &fakeReplayEventStore{}, nil)
		},
	}
	valid := map[string]string{
		"work-items query":    `{"scope_id":"s1","limit":5}`,
		"dead-letters query":  `{"limit":5}`,
		"decisions query":     `{"repository_id":"r1","source_run_id":"run1"}`,
		"replay-events query": `{"scope_id":"s1","limit":5}`,
	}
	typo := map[string]string{
		"work-items query":    `{"scope_id":"s1","limit":5,"limt":5}`,
		"dead-letters query":  `{"limit":5,"limt":5}`,
		"decisions query":     `{"repository_id":"r1","source_run_id":"run1","repository_d":"x"}`,
		"replay-events query": `{"scope_id":"s1","limit":5,"limt":5}`,
	}
	typoField := map[string]string{
		"work-items query":    "limt",
		"dead-letters query":  "limt",
		"decisions query":     "repository_d",
		"replay-events query": "limt",
	}

	for name, post := range serve {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			unknown := typoField[name]
			rec := post(typo[name])
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("unknown field: status = %d, want %d; body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if body := decodeJSONBody(t, rec); !strings.Contains(body["detail"].(string), unknown) {
				t.Fatalf("unknown field: detail %q does not name %q", body["detail"], unknown)
			}

			rec = post(valid[name])
			if rec.Code != http.StatusOK {
				t.Fatalf("valid body: status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
		})
	}
}

// TestStrictDecodeRejectsTrailingData proves a second JSON value after the
// request object fails closed, mirroring the reindex precedent (#11766).
func TestStrictDecodeRejectsTrailingData(t *testing.T) {
	t.Parallel()
	rec := serveWorkItems(t, `{"scope_id":"s1"} {}`, &fakeWorkItemStore{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing data: status = %d, want %d; body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

// TestStrictDecodeEmptyAndMalformedUnchanged pins the pre-existing closed
// behavior for empty and malformed bodies (#11766).
func TestStrictDecodeEmptyAndMalformedUnchanged(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"", "{oops"} {
		rec := serveWorkItems(t, body, &fakeWorkItemStore{}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want %d; body: %s", body, rec.Code, http.StatusBadRequest, rec.Body.String())
		}
		if got := decodeJSONBody(t, rec); got["detail"] == "" {
			t.Fatalf("body %q: want a non-empty detail", body)
		}
	}
}
