// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestWorkingContextFragmentDeclaresBoundedRoute pins the request contract of
// GET /api/v0/repositories/{repo_id}/working-context (#12645): one GET
// operation with scoped-token support, the repo_id path parameter plus one
// optional environment query parameter capped at 128 characters (the handler's
// 400 bound), and the error responses the handler can write.
func TestWorkingContextFragmentDeclaresBoundedRoute(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(WorkingContext), ",")
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("WorkingContext: fragment is not valid JSON: %v", err)
	}
	const path = "/api/v0/repositories/{repo_id}/working-context"
	if len(doc) != 1 {
		t.Fatalf("fragment declares %d paths, want only %s", len(doc), path)
	}
	get, ok := doc[path]["get"]
	if !ok || len(doc[path]) != 1 {
		t.Fatalf("%s: want exactly one get operation, got %v", path, doc[path])
	}
	if got := get["operationId"]; got != "getRepositoryWorkingContext" {
		t.Errorf("operationId = %v, want getRepositoryWorkingContext", got)
	}
	if got := get["x-scoped-token-support"]; got != true {
		t.Errorf("x-scoped-token-support = %v, want true", got)
	}

	params, _ := get["parameters"].([]any)
	var sawRepoID, sawEnvironment bool
	for _, raw := range params {
		param, _ := raw.(map[string]any)
		switch {
		case param["$ref"] == "#/components/parameters/RepoId":
			sawRepoID = true
		case param["name"] == "environment":
			sawEnvironment = true
			schema, _ := param["schema"].(map[string]any)
			if param["in"] != "query" || param["required"] != false || schema["maxLength"] != float64(128) {
				t.Errorf("environment parameter = %v, want optional query string with maxLength 128", param)
			}
		default:
			t.Errorf("unexpected parameter %v", param)
		}
	}
	if !sawRepoID || !sawEnvironment {
		t.Errorf("parameters = %v, want RepoId and environment", params)
	}

	responses, _ := get["responses"].(map[string]any)
	for _, code := range []string{"200", "400", "404", "500", "501", "503", "504"} {
		if _, ok := responses[code]; !ok {
			t.Errorf("responses missing %s", code)
		}
	}
}
