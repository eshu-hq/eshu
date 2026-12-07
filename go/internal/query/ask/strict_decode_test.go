// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ask

import (
	"net/http"
	"strings"
	"testing"
)

// TestAskDecodeErrorNamesUnknownField proves both POST /api/v0/ask decode
// paths (JSON and SSE) name the misspelled field in their decode-error 400
// (#11766 review round 2, PR #12278): the fixed "invalid JSON body" detail
// gains querycontract.UnknownFieldSuffix, which carries only the field name
// from Go's unknown-field error. A valid body is unaffected, and a
// non-unknown-field decode error keeps the bare fixed message.
func TestAskDecodeErrorNamesUnknownField(t *testing.T) {
	t.Parallel()

	serve := map[string]func(h *Handler, body string) (int, string){
		"json": func(h *Handler, body string) (int, string) {
			w := postAsk(h, body)
			return w.Code, w.Body.String()
		},
		"sse": func(h *Handler, body string) (int, string) {
			w := postAskSSE(h, body)
			return w.Code, w.Body.String()
		},
	}

	for name, do := range serve {
		t.Run(name+"/unknown field is named", func(t *testing.T) {
			t.Parallel()
			h := &Handler{Asker: &fakeAsker{}}
			code, body := do(h, `{"question":"how many repos?","questoin":"oops"}`)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", code, body)
			}
			if !strings.Contains(body, "invalid JSON body") {
				t.Fatalf("body = %s, want fixed message %q", body, "invalid JSON body")
			}
			if !strings.Contains(body, "unknown field") {
				t.Fatalf("body = %s, want it to name the unknown field", body)
			}
			if !strings.Contains(body, "questoin") {
				t.Fatalf("body = %s, want it to name the misspelled field", body)
			}
		})

		t.Run(name+"/valid body unaffected", func(t *testing.T) {
			t.Parallel()
			h := &Handler{Asker: &fakeAsker{}}
			code, body := do(h, `{"question":"how many repos?"}`)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", code, body)
			}
			if strings.Contains(body, "unknown field") {
				t.Fatalf("valid body answers with unknown-field suffix: %s", body)
			}
		})

		t.Run(name+"/other decode error keeps bare message", func(t *testing.T) {
			t.Parallel()
			h := &Handler{Asker: &fakeAsker{}}
			code, body := do(h, `{`)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", code, body)
			}
			if !strings.Contains(body, "invalid JSON body") {
				t.Fatalf("body = %s, want fixed message %q", body, "invalid JSON body")
			}
			if strings.Contains(body, "unknown field") {
				t.Fatalf("body = %s, want bare fixed message without unknown-field suffix", body)
			}
		})
	}
}

// TestAskDecodeErrorNamesFieldNotValue proves the unknown-field suffix
// carries only the misspelled key, never the value sent under it.
func TestAskDecodeErrorNamesFieldNotValue(t *testing.T) {
	t.Parallel()

	const canary = "CANARY-VALUE-MUST-NOT-ECHO"
	h := &Handler{Asker: &fakeAsker{}}
	w := postAsk(h, `{"question":"hi","questoin":"`+canary+`"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), canary) {
		t.Fatalf("body echoes a request value: %s", w.Body.String())
	}
}
