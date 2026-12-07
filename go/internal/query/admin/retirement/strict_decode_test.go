// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestStrictDecodeRejectsUnknownField proves the repository-retirements
// route answers an unknown JSON field with 400 naming that field (#11766).
func TestStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()
	fx := newGuardedFixture()
	mux := http.NewServeMux()
	fx.handler.Mount(mux)
	rec := serveRetire(mux, context.Background(), http.MethodPost,
		`{"repositories":["trigger-repo"],"reason":"repository archived","idempotency_key":"key-1","repositorie":["x"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "repositorie") {
		t.Fatalf("body does not name unknown field: %s", rec.Body.String())
	}
}
