// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package playbook

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestQueryPlaybookResolveNamesUnknownField proves the strict-decoded
// resolve route names the misspelled field in its decode-error 400 without
// echoing any request value (#11766 review round 2, PR #12278): the fixed
// operator message gains querycontract.UnknownFieldSuffix, a valid body is
// unaffected, and a non-unknown-field decode error keeps the bare fixed
// message.
func TestQueryPlaybookResolveNamesUnknownField(t *testing.T) {
	t.Parallel()

	const fixedMessage = "invalid query playbook resolve request"

	serve := func(body string) *httptest.ResponseRecorder {
		handler := &Handler{Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		handler.Mount(mux)
		req := httptest.NewRequest(http.MethodPost, "/api/v0/query-playbooks/resolve", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	t.Run("unknown field is named", func(t *testing.T) {
		t.Parallel()
		rec := serve(`{"playbook_id":"service_story_citation","inputs":{},"playbook_iid":"oops"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, fixedMessage) {
			t.Fatalf("body = %s, want fixed message %q", body, fixedMessage)
		}
		if !strings.Contains(body, "unknown field") || !strings.Contains(body, "playbook_iid") {
			t.Fatalf("body = %s, want it to name the unknown field", body)
		}
	})

	t.Run("valid body unaffected", func(t *testing.T) {
		t.Parallel()
		rec := serve(`{"playbook_id":"service_story_citation","inputs":{"service_name":"payments-api","environment":"prod"}}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "unknown field") {
			t.Fatalf("valid body answers with unknown-field suffix: %s", rec.Body.String())
		}
	})

	t.Run("other decode error keeps bare message", func(t *testing.T) {
		t.Parallel()
		rec := serve(`{`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, fixedMessage) {
			t.Fatalf("body = %s, want fixed message %q", body, fixedMessage)
		}
		if strings.Contains(body, "unknown field") {
			t.Fatalf("body = %s, want bare fixed message without unknown-field suffix", body)
		}
	})
}
