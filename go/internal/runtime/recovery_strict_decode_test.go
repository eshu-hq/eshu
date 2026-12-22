// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRecoveryHandlerOversizedBodyReturns413 pins issue #10203 finding L8:
// the three recovery admin routes cap request bodies at 64 KiB and answer
// 413 (not 400, and never an unbounded decode) when a body exceeds it.
func TestRecoveryHandlerOversizedBodyReturns413(t *testing.T) {
	t.Parallel()

	pad := strings.Repeat("a", 70*1024)
	routes := []struct {
		name  string
		path  string
		serve func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request)
		body  string
	}{
		{
			name:  "replay",
			path:  "/admin/replay",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) { h.handleReplay(w, r) },
			body:  `{"stage":"projector","scope_ids":["` + pad + `"]}`,
		},
		{
			name: "replay collector generations",
			path: "/admin/replay-collector-generations",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) {
				h.handleReplayCollectorGenerations(w, r)
			},
			body: `{"collector_kind":"git","scope_ids":["` + pad + `"]}`,
		},
		{
			name:  "refinalize",
			path:  "/admin/refinalize",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) { h.handleRefinalize(w, r) },
			body:  `{"scope_ids":["` + pad + `"]}`,
		},
	}
	for _, route := range routes {
		route := route
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body)))
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413 for a >64KiB body", rec.Code)
			}
		})
	}
}

// TestRecoveryHandlerStrictDecode proves the three runtime recovery admin
// routes fail closed on unknown fields and trailing data (#11766 review),
// matching the querycontract.ReadJSON contract: unknown answers 400 naming
// the field, valid bodies are unchanged, and empty/malformed bodies stay 400.
func TestRecoveryHandlerStrictDecode(t *testing.T) {
	t.Parallel()

	routes := []struct {
		name  string
		path  string
		serve func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request)
		valid string
		typo  string
		field string
	}{
		{
			name:  "replay",
			path:  "/admin/replay",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) { h.handleReplay(w, r) },
			valid: `{"stage":"projector","scope_ids":["s1"],"limit":5}`,
			typo:  `{"stage":"projector","scope_id":["s1"]}`,
			field: "scope_id",
		},
		{
			name: "replay collector generations",
			path: "/admin/replay-collector-generations",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) {
				h.handleReplayCollectorGenerations(w, r)
			},
			valid: `{"collector_kind":"git","scope_ids":["s1"],"limit":5}`,
			typo:  `{"collector_kind":"git","collector_knd":"git"}`,
			field: "collector_knd",
		},
		{
			name:  "refinalize",
			path:  "/admin/refinalize",
			serve: func(h *RecoveryHandler, w http.ResponseWriter, r *http.Request) { h.handleRefinalize(w, r) },
			valid: `{"scope_ids":["s1"]}`,
			typo:  `{"scope_id":["s1"]}`,
			field: "scope_id",
		},
	}
	for _, route := range routes {
		route := route
		t.Run(route.name+" unknown field", func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.typo)))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), route.field) {
				t.Fatalf("status = %d body = %s, want 400 naming %q", rec.Code, rec.Body.String(), route.field)
			}
		})
		t.Run(route.name+" trailing data", func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.valid+" {}")))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
			}
		})
		t.Run(route.name+" valid unchanged", func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.valid)))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s, want 200", rec.Code, rec.Body.String())
			}
		})
		t.Run(route.name+" empty body", func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader("")))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
			}
		})
		t.Run(route.name+" malformed body", func(t *testing.T) {
			t.Parallel()
			handler := mustNewRecoveryHandler(t, &fakeRecoveryStore{})
			rec := httptest.NewRecorder()
			route.serve(handler, rec, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(`{`)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
			}
		})
	}
}
