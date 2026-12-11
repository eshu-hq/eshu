// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/repository/readmodel"
)

// TestOpenAPIDocumentsTheRepositoryRefConflict pins the #12492 wire contract:
// the tree and content routes document the structured ref conflict as their
// 409, the RepositoryRefConflictError code enum is exactly the readmodel ref
// conflict codes, and the schema carries every key the handler emits.
func TestOpenAPIDocumentsTheRepositoryRefConflict(t *testing.T) {
	t.Parallel()
	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("OpenAPI spec is not JSON: %v", err)
	}
	field := func(value any, keys ...string) any {
		for _, key := range keys {
			object, ok := value.(map[string]any)
			if !ok {
				t.Fatalf("spec path %v: %q is not an object", keys, key)
			}
			value = object[key]
		}
		return value
	}

	for _, path := range []string{
		"/api/v0/repositories/{repo_id}/tree",
		"/api/v0/repositories/{repo_id}/content",
	} {
		if got := field(spec, "paths", path, "get", "responses", "409", "$ref"); got != "#/components/responses/RepositoryRefConflict" {
			t.Fatalf("%s 409 = %v, want the RepositoryRefConflict response", path, got)
		}
	}
	if field(spec, "components", "responses", "RepositoryRefConflict", "description") == nil {
		t.Fatal("components.responses lacks RepositoryRefConflict")
	}

	properties := field(spec, "components", "schemas", "RepositoryRefConflictError", "properties")
	codes, ok := field(properties, "code", "enum").([]any)
	if !ok {
		t.Fatalf("RepositoryRefConflictError.code enum = %v, want a list", field(properties, "code", "enum"))
	}
	wantCodes := []querycontract.ErrorCode{readmodel.RefNotIndexedCode, readmodel.RefMetadataUnavailableCode}
	if len(codes) != len(wantCodes) {
		t.Fatalf("RepositoryRefConflictError.code enum = %v, want %v", codes, wantCodes)
	}
	for i, code := range wantCodes {
		if codes[i] != string(code) {
			t.Fatalf("RepositoryRefConflictError.code enum = %v, want %v", codes, wantCodes)
		}
	}

	emitted := readmodel.RefVerdict{RequestedRef: "main", RequestedRefHeadSHA: "def456", IndexedRef: "abc123"}.ConflictDetails()
	for key := range emitted {
		if field(properties, key) == nil {
			t.Fatalf("RepositoryRefConflictError lacks %q, which the handler emits", key)
		}
	}
	documented, ok := properties.(map[string]any)
	if !ok {
		t.Fatalf("RepositoryRefConflictError.properties = %v, want an object", properties)
	}
	for key := range documented {
		if _, ok := emitted[key]; !ok && key != "code" {
			t.Fatalf("RepositoryRefConflictError documents %q, which the handler never emits", key)
		}
	}
}
