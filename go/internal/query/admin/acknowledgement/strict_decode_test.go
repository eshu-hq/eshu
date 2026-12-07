// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// TestStrictDecodeRejectsUnknownField proves every acknowledgement route
// answers an unknown JSON field with 400 naming that field (#11766).
func TestStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, path, typo, unknown string }{
		{"acknowledge", acknowledgeRoute, `{"collector_kind":"security_alert","instance_id":"alerts","scope_id":"scope-a","reason":"expected","idempotency_key":"k1","scope_d":"x"}`, "scope_d"},
		{"collector-failures query", listRoute, `{"collector_kind":"security_alert","instance_id":"alerts","limit":2,"limt":2}`, "limt"},
		{"acknowledgements query", queryRoute, `{"instance_id":"alerts","limit":5,"limt":5}`, "limt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parts := fixture(t)
			mux := http.NewServeMux()
			parts.handler.Mount(mux)
			rec := serveAck(mux, auth.ContextWithAuthContext(context.Background(), adminAuth()), http.MethodPost, tc.path, tc.typo)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.unknown) {
				t.Fatalf("body does not name %q: %s", tc.unknown, rec.Body.String())
			}
		})
	}
}
