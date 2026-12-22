// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded request bodies (#11766): every inline
// application/json request schema the handlers strict-decode through
// querycontract.ReadJSON (unknown field answers 400, trailing data answers
// 400) must declare additionalProperties:false, or the spec advertises
// bodies the handler rejects. Compare is the last fragment spliced into
// spec.go, so it ends with the paths-object closer ("},", not ","); the
// merge below trims exactly one trailing comma per fragment.
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	fragment := func(t *testing.T, raw, where string, closer bool) map[string]any {
		t.Helper()
		trimmed := strings.TrimSpace(raw)
		if closer {
			// Compare is the last fragment spliced into spec.go, so it
			// ends with the paths-object closer ("},", not ",").
			if !strings.HasSuffix(trimmed, "},") {
				t.Fatalf("compare fragment lost its paths-object closer; spec assembly changed")
			}
			trimmed = strings.TrimSuffix(trimmed, "},")
		} else {
			trimmed = strings.TrimSuffix(trimmed, ",")
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
			t.Fatalf("%s: fragment is not valid JSON: %v", where, err)
		}
		return doc
	}

	// doc merges every fragment in this package that carries a
	// strict-decoded request body, the same way openapi/spec.go
	// concatenates them into the published document.
	doc := map[string]any{}
	for _, tc := range []struct {
		raw    string
		where  string
		closer bool
	}{
		{Admin, "Admin", false},
		{AdminQueries, "AdminQueries", false},
		{CollectorTerminalFailureAcknowledgement, "CollectorTerminalFailureAcknowledgement", false},
		{Compare, "Compare", true},
		{RepositoryRetirement, "RepositoryRetirement", false},
		{ScopeRetirement, "ScopeRetirement", false},
		{WorkflowRetireUnclaimed, "WorkflowRetireUnclaimed", false},
		{NVDBaselineTrip, "NVDBaselineTrip", false},
		{NVDBaselineControl, "NVDBaselineControl", false},
	} {
		for path, node := range fragment(t, tc.raw, tc.where, tc.closer) {
			if _, dup := doc[path]; dup {
				t.Fatalf("%s: duplicate path key %q across status fragments", tc.where, path)
			}
			doc[path] = node
		}
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	requestSchema := func(t *testing.T, method, path string) map[string]any {
		t.Helper()
		route, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("status fragments missing path %s", path)
		}
		op := child(t, route, method, path)
		body := child(t, op, "requestBody", path+" "+method)
		content := child(t, body, "content", path+" "+method)
		jsonBody := child(t, content, "application/json", path+" "+method)
		return child(t, jsonBody, "schema", path+" "+method)
	}

	routes := []struct{ method, path string }{
		// Owner: query/admin (handler.go, recovery paths).
		{"post", "/api/v0/admin/refinalize"},
		{"post", "/api/v0/admin/reindex"},
		{"post", "/api/v0/admin/recover-generations"},
		// Owner: query/admin queries (work items, decisions, dead
		// letters, input-invalid, poisoned links, mutations, replay,
		// reopen, backfill).
		{"post", "/api/v0/admin/work-items/query"},
		{"post", "/api/v0/admin/decisions/query"},
		{"post", "/api/v0/admin/dead-letters/query"},
		{"post", "/api/v0/admin/input-invalid-facts/query"},
		{"post", "/api/v0/admin/changed-since/poisoned-links/query"},
		{"post", "/api/v0/admin/dead-letter"},
		{"post", "/api/v0/admin/skip"},
		{"post", "/api/v0/admin/replay"},
		{"post", "/api/v0/admin/reopen"},
		{"post", "/api/v0/admin/backfill"},
		{"post", "/api/v0/admin/replay-events/query"},
		// Owner: collector-failure acknowledgement queries.
		{"post", "/api/v0/admin/collector-failures/acknowledge"},
		{"post", "/api/v0/admin/collector-failures/acknowledgements/query"},
		{"post", "/api/v0/admin/collector-failures/query"},
		// Owner: query/compare.
		{"post", "/api/v0/compare/environments"},
		// Owner: query/admin retirement and unclaimed-workflow flows.
		{"post", "/api/v0/admin/repository-retirements"},
		{"post", "/api/v0/admin/scope-retirements"},
		{"post", "/api/v0/admin/workflow-retire-unclaimed"},
		{"post", "/api/v0/admin/nvd-baseline-trip/close"},
		{"post", "/api/v0/admin/nvd-baseline/pause"},
		{"post", "/api/v0/admin/nvd-baseline/resume"},
	}
	for _, route := range routes {
		schema := requestSchema(t, route.method, route.path)
		if schema["additionalProperties"] != false {
			t.Errorf("%s %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
				route.method, route.path, schema["additionalProperties"])
		}
	}
}
