// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestExplainDependencyPathStrictDecodeRejectsUnknownField proves an
// undeclared key on explain-dependency-path answers 400 naming the field
// (#11766 review). The MCP explain_dependency_path dispatcher forwards the
// caller's argument map unchanged, so this route rejection is what an MCP
// caller sending an extra key now observes; the tool schema declares the
// object closed to match.
func TestExplainDependencyPathStrictDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	rec := serveImpactRequest(t, handler, "/api/v0/impact/explain-dependency-path",
		`{"source":"a","target":"b","enviroment":"prod"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "enviroment") {
		t.Fatalf("body does not name unknown field: %s", rec.Body.String())
	}
}
