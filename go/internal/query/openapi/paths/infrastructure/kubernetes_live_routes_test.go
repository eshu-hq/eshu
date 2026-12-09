// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestKubernetesLiveFragmentDeclaresEveryLiveRoute(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(KubernetesLive), ",")
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("KubernetesLive is not valid JSON: %v", err)
	}
	want := []string{
		"/api/v0/kubernetes/resources",
		"/api/v0/kubernetes/resources/summary",
		"/api/v0/kubernetes/topology/{object_id}",
	}
	if len(doc) != len(want) {
		t.Fatalf("KubernetesLive declares %d paths, want %d", len(doc), len(want))
	}
	for _, path := range want {
		get, ok := doc[path]["get"]
		if !ok {
			t.Fatalf("KubernetesLive missing GET %s", path)
		}
		var limitRequired bool
		params, _ := get["parameters"].([]any)
		for _, raw := range params {
			p, _ := raw.(map[string]any)
			if p["name"] == "limit" && p["required"] == true {
				limitRequired = true
			}
		}
		if path != "/api/v0/kubernetes/topology/{object_id}" && !limitRequired {
			t.Errorf("GET %s does not declare a required limit", path)
		}
	}
}
