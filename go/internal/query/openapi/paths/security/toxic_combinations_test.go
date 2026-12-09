// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToxicCombinationsOpenAPIFragmentIsValidAndScoped(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal security Routes fragment: %v", err)
	}
	op, ok := parsed["/api/v0/security/toxic-combinations"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/toxic-combinations operation")
	}
	if op["operationId"] != "listToxicCombinations" {
		t.Fatalf("operationId = %v, want listToxicCombinations", op["operationId"])
	}
	if scoped, ok := op["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("x-scoped-token-support = %v, want true", op["x-scoped-token-support"])
	}

	findingsOp, ok := parsed["/api/v0/security/findings"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/findings operation")
	}
	if findingsOp["operationId"] != "listCloudSecurityFindings" {
		t.Fatalf("operationId = %v, want listCloudSecurityFindings", findingsOp["operationId"])
	}
	if scoped, ok := findingsOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("findings x-scoped-token-support = %v, want true", findingsOp["x-scoped-token-support"])
	}
	for _, want := range []string{`"/api/v0/security/toxic-combinations"`, `"/api/v0/security/findings"`} {
		if !strings.Contains(Routes, want) || !strings.Contains(Routes, `"#/components/schemas/PaginationMetadata"`) {
			t.Fatalf("security Routes missing %s PaginationMetadata $ref", want)
		}
	}
	if !strings.Contains(Routes, "pending forward-compatible rollup hint") {
		t.Fatal("findings OpenAPI description must mark count_security_findings as a pending rollup hint until #12417 and eshu-mcp#106 land")
	}

	summaryOp, ok := parsed["/api/v0/security/findings/summary"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/findings/summary operation")
	}
	if summaryOp["operationId"] != "summarizeCloudSecurityFindings" {
		t.Fatalf("operationId = %v, want summarizeCloudSecurityFindings", summaryOp["operationId"])
	}
	if scoped, ok := summaryOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("findings/summary x-scoped-token-support = %v, want true", summaryOp["x-scoped-token-support"])
	}

	cveOp, ok := parsed["/api/v0/security/cve/{cve_id}/correlation"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/cve/{cve_id}/correlation operation")
	}
	if cveOp["operationId"] != "correlateSecurityCVE" {
		t.Fatalf("operationId = %v, want correlateSecurityCVE", cveOp["operationId"])
	}
	if scoped, ok := cveOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("cve correlation x-scoped-token-support = %v, want true", cveOp["x-scoped-token-support"])
	}
}
