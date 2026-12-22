// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserSessionContextSwitchDocumentsSameTenantGrantGating(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var doc map[string]struct {
		Patch struct {
			Summary     string `json:"summary"`
			Description string `json:"description"`
		} `json:"patch"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal auth Routes OpenAPI fragment: %v", err)
	}

	pathSpec, ok := doc["/api/v0/auth/browser-session/context"]
	if !ok {
		t.Fatal("missing /api/v0/auth/browser-session/context path in auth Routes fragment")
	}
	for _, want := range []string{"same tenant", "tenant_scope_grants", "Cross-tenant switching is refused"} {
		if !strings.Contains(pathSpec.Patch.Description, want) {
			t.Fatalf("PATCH description missing %q: %s", want, pathSpec.Patch.Description)
		}
	}
	if strings.Contains(pathSpec.Patch.Description, "another active tenant/workspace") {
		t.Fatalf("PATCH description still contains stale cross-tenant text: %s", pathSpec.Patch.Description)
	}
}
