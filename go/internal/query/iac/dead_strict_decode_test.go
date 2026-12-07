// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"net/http"
	"strings"
	"testing"
)

// TestHandleDeadIaCRejectsUnknownField proves the dead-IaC route strictly
// decodes like every other route (#11766 review): an unknown field is 400
// naming the field, not silently ignored.
func TestHandleDeadIaCRejectsUnknownField(t *testing.T) {
	t.Parallel()
	var listCalls int
	h := &Handler{Content: smallDeadBoundsStore([]string{"repository:r_body"}, &listCalls)}
	rec := serveDeadIaC(t, h, []byte(`{"repo_id":"repository:r_body","pad":"x"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "pad") {
		t.Fatalf("body does not name unknown field: %s", rec.Body.String())
	}
}
