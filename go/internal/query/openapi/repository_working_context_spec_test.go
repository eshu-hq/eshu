// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"encoding/json"
	"testing"
)

// TestSpecExposesRepositoryWorkingContextRoute proves Spec() splices the
// working-context fragment into the served document (#12645).
func TestSpecExposesRepositoryWorkingContextRoute(t *testing.T) {
	t.Parallel()

	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(Spec()), &doc); err != nil {
		t.Fatalf("json.Unmarshal(Spec()) error = %v", err)
	}
	const route = "/api/v0/repositories/{repo_id}/working-context"
	op, ok := doc.Paths[route]["get"]
	if !ok {
		t.Fatalf("OpenAPI Spec() missing GET %s", route)
	}
	if op.OperationID != "getRepositoryWorkingContext" {
		t.Fatalf("GET %s operationId = %q, want getRepositoryWorkingContext", route, op.OperationID)
	}
}
