// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi_test

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/openapi"
)

func TestEntityRefSchemaDeclaresCloudResourceFields(t *testing.T) {
	t.Parallel()

	var doc struct {
		Components struct {
			Schemas struct {
				EntityRef struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"EntityRef"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(openapi.Spec()), &doc); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	for _, field := range []string{
		"kind", "next_selector", "resource_id", "arn",
		"resource_type", "provider", "account_id", "region", "environment",
	} {
		if _, ok := doc.Components.Schemas.EntityRef.Properties[field]; !ok {
			t.Errorf("EntityRef schema missing %q property", field)
		}
	}
}
