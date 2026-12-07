// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSetupHandlersNameUnknownField proves the credential-bearing setup
// handlers name the misspelled field in their 400 without echoing any
// request value (#11766 review round 2): the fixed operator message
// gains querycontract.UnknownFieldSuffix, which carries only the field
// name from Go's unknown-field error.
func TestSetupHandlersNameUnknownField(t *testing.T) {
	t.Parallel()

	const canary = "CANARY-SECRET-VALUE"
	cases := []struct{ name, path, body string }{
		{"claim", "/api/v0/auth/setup/claim", `{"username":"admin","password":"` + canary + `","passwrod":"` + canary + `"}`},
		{"admin", "/api/v0/auth/setup/admin", `{"username":"admin","password":"` + canary + `","new_password":"` + canary + `","new_passwrod":"` + canary + `"}`},
		{"mfa", "/api/v0/auth/setup/mfa", `{"username":"admin","password":"` + canary + `","passwrod":"` + canary + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeSetupStore{needsSetup: true, validUsername: "admin", validPassword: "generated-pw"}
			handler := &SetupHandler{Store: store}
			mux := http.NewServeMux()
			handler.Mount(mux)
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "unknown field") {
				t.Fatalf("body = %s, want it to name the unknown field", body)
			}
			if strings.Contains(body, canary) {
				t.Fatalf("body echoes a request value: %s", body)
			}
		})
	}
}
