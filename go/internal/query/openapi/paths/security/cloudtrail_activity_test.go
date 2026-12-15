// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCloudTrailActivityOpenAPIDocumentsRouteAndNotObservedReasons(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal security Routes fragment: %v", err)
	}
	op, ok := parsed["/api/v0/security/cloudtrail/activity"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/cloudtrail/activity operation")
	}
	if op["operationId"] != "listSecurityCloudTrailActivity" {
		t.Fatalf("operationId = %v, want listSecurityCloudTrailActivity", op["operationId"])
	}
	for _, want := range []string{
		`"finding_uid"`, `"account_id"`, `"region"`, `"anchor_kind"`, `"anchor_value"`,
		`"NOT_OBSERVED"`, `"permission_denied"`, `"uncollected"`,
		`"has_more"`, `"next_offset"`, `"#/components/responses/InternalError"`,
	} {
		if !strings.Contains(securityCloudTrailActivityRoutes, want) {
			t.Fatalf("cloudtrail activity OpenAPI fragment missing %s", want)
		}
	}
}
