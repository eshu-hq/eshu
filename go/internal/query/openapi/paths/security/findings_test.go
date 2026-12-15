// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestFindingsOpenAPIDocumentsViewAndSummarySort pins #12853: the security
// findings OpenAPI fragments document view=compact|full on /findings and
// sort=count_desc|critical_desc|key_asc on /findings/summary.
func TestFindingsOpenAPIDocumentsViewAndSummarySort(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal security Routes fragment: %v", err)
	}
	if _, ok := parsed["/api/v0/security/findings"]["get"]; !ok {
		t.Fatal("missing GET /api/v0/security/findings operation")
	}
	if _, ok := parsed["/api/v0/security/findings/summary"]["get"]; !ok {
		t.Fatal("missing GET /api/v0/security/findings/summary operation")
	}
	for _, want := range []string{`"name": "view"`, `"compact"`, `"full"`} {
		if !strings.Contains(securityFindingsRoutes, want) {
			t.Fatalf("findings OpenAPI fragment missing %s", want)
		}
	}
	for _, want := range []string{`"name": "sort"`, `"count_desc"`, `"critical_desc"`, `"key_asc"`} {
		if !strings.Contains(securityFindingsSummaryRoutes, want) {
			t.Fatalf("findings/summary OpenAPI fragment missing %s", want)
		}
	}
}
