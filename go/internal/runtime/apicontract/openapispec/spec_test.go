// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapispec

import (
	"encoding/json"
	"testing"
)

func TestSpecReturnsValidOpenAPIDocument(t *testing.T) {
	t.Parallel()
	var doc struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(Spec()), &doc); err != nil {
		t.Fatalf("unmarshal Spec(): %v", err)
	}
	if doc.OpenAPI == "" || len(doc.Paths) == 0 {
		t.Fatalf("unexpected spec header=%q paths=%d", doc.OpenAPI, len(doc.Paths))
	}
}
