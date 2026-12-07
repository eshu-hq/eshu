// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded suppression mutation (#11766):
// createVulnerabilitySuppression decodes through
// readVulnerabilitySuppressionMutationJSON with
// DisallowUnknownFields (query/supply/chain/suppression_mutation.go:153)
// into VulnerabilitySuppressionMutationRequest, so the request schema
// and its nested scope object must declare
// additionalProperties:false with exactly the decoded fields —
// including scope.workload_repository_id
// (vulnerabilitysuppressionv1.Scope), which an earlier fragment
// omitted while the closed schema rejected it and the handler
// accepts it.
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(suppressionMutation)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("suppressionMutation: fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}
	exact := func(t *testing.T, node map[string]any, where string, keys ...string) map[string]any {
		t.Helper()
		if node["additionalProperties"] != false {
			t.Errorf("%s additionalProperties = %#v, want false (handler strict-decodes)", where, node["additionalProperties"])
		}
		props := child(t, node, "properties", where)
		want := make(map[string]bool, len(keys))
		for _, key := range keys {
			want[key] = true
			if _, ok := props[key]; !ok {
				t.Errorf("%s: missing property %q (decoded struct field)", where, key)
			}
		}
		for key := range props {
			if !want[key] {
				t.Errorf("%s: phantom property %q not accepted by the decoded struct", where, key)
			}
		}
		return props
	}

	const path = "/api/v0/supply-chain/impact/suppressions"
	route, ok := doc[path].(map[string]any)
	if !ok {
		t.Fatalf("fragment paths missing %s", path)
	}
	op := child(t, route, "post", path)
	body := child(t, op, "requestBody", path+" post")
	content := child(t, body, "content", path+" post")
	schema := child(t, child(t, content, "application/json", path+" post"), "schema", path+" post")

	// Owner: VulnerabilitySuppressionMutationRequest.
	top := exact(t, schema, "post "+path+" $",
		"suppression_id", "justification", "authored_at", "expires_at",
		"reason", "evidence_ref", "scope")
	// Owner: vulnerabilitysuppressionv1.Scope (eleven fields).
	exact(t, child(t, top, "scope", "post "+path), "post "+path+" $.scope",
		"cve_id", "advisory_id", "package_id", "purl", "repository_id",
		"subject_digest", "evidence_path", "environment", "workload_id",
		"workload_repository_id", "service_id")
}
