// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStrictRequestSchemaClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("Routes: invalid JSON fragment: %v", err)
	}

	route := doc["/api/v0/deployment-config/query"].(map[string]any)
	op := route["post"].(map[string]any)
	schema := op["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	if schema["additionalProperties"] != false {
		t.Fatalf("additionalProperties = %#v, want false", schema["additionalProperties"])
	}

	props := schema["properties"].(map[string]any)
	want := map[string]bool{
		"repo_id":      true,
		"service_id":   true,
		"service_name": true,
		"config_kind":  true,
		"provider":     true,
		"jndi_name":    true,
		"host":         true,
		"limit":        true,
		"cursor":       true,
	}
	for k := range want {
		if _, ok := props[k]; !ok {
			t.Errorf("request schema missing property %q", k)
		}
	}
	for k := range props {
		if !want[k] {
			t.Errorf("request schema contains unexpected property %q", k)
		}
	}
}
