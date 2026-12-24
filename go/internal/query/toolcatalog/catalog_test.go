// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/toolprobe"
)

// TestReadOnlyTools pins the exact captured tool count. Adding or removing
// a tool in the satellite surface requires recapturing the artifact and
// updating this count in the same change (the mcp-schema-drift gate's
// tool-count rule).
func TestReadOnlyTools(t *testing.T) {
	t.Parallel()
	if got, want := len(ReadOnlyTools()), 219; got != want {
		t.Fatalf("len(ReadOnlyTools()) = %d, want %d", got, want)
	}
}

// TestArtifactLoads pins the embedded snapshot: it must parse, carry the
// captured surface, and keep every tool routable.
func TestArtifactLoads(t *testing.T) {
	t.Parallel()
	tools := ReadOnlyTools()
	if len(tools) < 200 {
		t.Fatalf("ReadOnlyTools() = %d tools, want the captured satellite surface", len(tools))
	}
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Name == "" || tool.Description == "" || tool.InputSchema == nil {
			t.Fatalf("tool %+v is incomplete", tool)
		}
		if seen[tool.Name] {
			t.Fatalf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
	}
	for _, want := range []string{"find_code", "find_symbol", "list_indexed_repositories", "ask"} {
		if !seen[want] {
			t.Fatalf("catalog missing %q", want)
		}
	}
}

// TestResolveFindCode proves a POST tool resolves to its query route with
// body keys sourced from the call arguments.
func TestResolveFindCode(t *testing.T) {
	t.Parallel()
	req, err := Resolve("find_code", map[string]any{"query": "main", "repo_id": "repo-1", "fields": []any{"name"}})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if req.Method != http.MethodPost || req.Path != "/api/v0/code/search" {
		t.Fatalf("Resolve() = %s %s, want POST /api/v0/code/search", req.Method, req.Path)
	}
	if req.Body["query"] != "main" || req.Body["repo_id"] != "repo-1" {
		t.Fatalf("Resolve() body = %v, want query/repo_id forwarded", req.Body)
	}
	if _, ok := req.Body["fields"]; ok {
		t.Fatalf("Resolve() body forwards fields; routes do not accept it")
	}
}

// TestResolvePathPlaceholder proves path arguments are escaped into the
// template and a missing one is refused before dispatch.
func TestResolvePathPlaceholder(t *testing.T) {
	t.Parallel()
	req, err := Resolve("get_workload_context", map[string]any{"workload_id": "payments api"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if req.Path != "/api/v0/workloads/payments%20api/context" {
		t.Fatalf("Resolve() path = %q, want escaped workload id", req.Path)
	}
	if _, err := Resolve("get_workload_context", map[string]any{}); err == nil {
		t.Fatal("Resolve() with missing workload_id = nil error, want refusal")
	}
}

// TestResolveDiscriminatorVariant proves a query_type-selected tool follows
// its variant route, while an unlisted query type keeps the base route with
// the caller's repo_id forwarded (the #7216 grant-selector contract).
func TestResolveDiscriminatorVariant(t *testing.T) {
	t.Parallel()
	story, err := Resolve("analyze_code_relationships", map[string]any{"query_type": "find_callees", "target": "F", "repo_id": "r1"})
	if err != nil {
		t.Fatalf("Resolve(find_callees) error = %v", err)
	}
	if story.Path != "/api/v0/code/relationships/story" || story.Body["direction"] != "outgoing" {
		t.Fatalf("Resolve(find_callees) = %s body=%v, want story route with outgoing direction", story.Path, story.Body)
	}
	base, err := Resolve("analyze_code_relationships", map[string]any{"query_type": "who_modifies", "target": "F", "repo_id": "r1"})
	if err != nil {
		t.Fatalf("Resolve(who_modifies) error = %v", err)
	}
	if base.Path != "/api/v0/code/relationships" || base.Body["repo_id"] != "r1" || base.Body["name"] != "F" || base.Body["query_type"] != "who_modifies" {
		t.Fatalf("Resolve(who_modifies) = %s body=%v, want fall-through route forwarding repo_id/name/query_type", base.Path, base.Body)
	}
}

// TestResolveEvidenceContinuityTools pins the tool-to-route mapping for the
// ten evidence-continuity capabilities (specs/evidence-continuity.v1.yaml):
// each named MCP tool must resolve to the capability's declared API route.
func TestResolveEvidenceContinuityTools(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"trace_deployment_chain":                   "POST /api/v0/impact/trace-deployment-chain",
		"list_supply_chain_impact_findings":        "GET /api/v0/supply-chain/impact/findings",
		"explain_supply_chain_impact":              "GET /api/v0/supply-chain/impact/explain",
		"list_secrets_iam_identity_trust_chains":   "GET /api/v0/secrets-iam/identity-trust-chains",
		"plan_developer_change":                    "POST /api/v0/impact/developer-change-plan",
		"compose_replatforming_plan":               "POST /api/v0/replatforming/plans",
		"list_observability_coverage_correlations": "GET /api/v0/observability/coverage/correlations",
		"get_documentation_evidence_packet":        "GET /api/v0/documentation/findings/f1/evidence-packet",
		"get_capability_catalog":                   "GET /api/v0/capabilities",
		"build_evidence_citation_packet":           "POST /api/v0/evidence/citations",
	}
	for tool, want := range cases {
		req, err := Resolve(tool, map[string]any{"finding_id": "f1"})
		if err != nil {
			t.Fatalf("Resolve(%s) error = %v", tool, err)
		}
		if got := req.Method + " " + req.Path; got != want {
			t.Errorf("Resolve(%s) = %q, want %q", tool, got, want)
		}
	}
}

// TestResolveUnknownTool pins the typed unknown-tool error.
func TestResolveUnknownTool(t *testing.T) {
	t.Parallel()
	if _, err := Resolve("definitely_not_a_tool", nil); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("Resolve() error = %v, want ErrUnknownTool", err)
	}
}

// TestRunReadOnlyToolEnvelope proves the runner executes through the handler
// and surfaces the canonical envelope.
func TestRunReadOnlyToolEnvelope(t *testing.T) {
	t.Parallel()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v0/code/search" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"count":0},"truth":null,"error":null}`))
	})
	env, value, isErr, err := RunReadOnlyTool(context.Background(), handler, "find_code", map[string]any{"query": "x"}, "", nil)
	if err != nil {
		t.Fatalf("RunReadOnlyTool() error = %v", err)
	}
	if env == nil || value != nil || isErr {
		t.Fatalf("RunReadOnlyTool() = (%v, %v, %v), want envelope only", env, value, isErr)
	}
}

// TestResolveNeverForwardsFields pins the F4 contract: "fields" is an MCP
// presentation filter, never a route input. No tool's captured query or
// body mapping may source it, and Resolve must never place it into
// Request.Query or Request.Body (strict handlers reject unknown fields).
func TestResolveNeverForwardsFields(t *testing.T) {
	t.Parallel()
	toolEntries, err := entries()
	if err != nil {
		t.Fatalf("entries() error = %v", err)
	}
	for _, entry := range toolEntries {
		groups := []struct {
			query []queryParam
			body  []bodyKey
		}{{entry.Query, entry.BodyKeys}}
		for _, variant := range entry.Variants {
			groups = append(groups, struct {
				query []queryParam
				body  []bodyKey
			}{variant.Query, variant.BodyKeys})
		}
		for _, group := range groups {
			for _, q := range group.query {
				if q.Key == "fields" || q.Arg == "fields" {
					t.Errorf("tool %q query mapping forwards fields: %+v", entry.Name, q)
				}
			}
			for _, b := range group.body {
				if b.Key == "fields" || b.Arg == "fields" {
					t.Errorf("tool %q body mapping forwards fields: %+v", entry.Name, b)
				}
			}
		}
	}
	resolved := 0
	for _, tool := range ReadOnlyTools() {
		for _, candidate := range toolprobe.Arguments(tool.InputSchema) {
			args := make(map[string]any, len(candidate)+1)
			for key, value := range candidate {
				args[key] = value
			}
			args["fields"] = []any{"name"}
			req, resolveErr := Resolve(tool.Name, args)
			if resolveErr != nil {
				continue
			}
			resolved++
			if _, ok := req.Query["fields"]; ok {
				t.Errorf("Resolve(%s) forwarded fields into Query: %v", tool.Name, req.Query)
			}
			if _, ok := req.Body["fields"]; ok {
				t.Errorf("Resolve(%s) forwarded fields into Body: %v", tool.Name, req.Body)
			}
			break
		}
	}
	if resolved < 200 {
		t.Fatalf("resolved %d tools, want at least 200 exercised through Resolve", resolved)
	}
	for _, name := range []string{
		"explain_dependency_path", "get_file_lines",
		"list_runtime_version_declarations", "list_deployment_config_inventory",
	} {
		var tool ToolDefinition
		for _, candidate := range ReadOnlyTools() {
			if candidate.Name == name {
				tool = candidate
				break
			}
		}
		if tool.Name == "" {
			t.Fatalf("ReadOnlyTools() missing %s", name)
		}
		args := toolprobe.Arguments(tool.InputSchema)[1]
		args["fields"] = []any{"name"}
		req, resolveErr := Resolve(name, args)
		if resolveErr != nil {
			t.Fatalf("Resolve(%s) error = %v", name, resolveErr)
		}
		_, inQuery := req.Query["fields"]
		_, inBody := req.Body["fields"]
		if inQuery || inBody {
			t.Fatalf("Resolve(%s) forwarded fields: query=%v body=%v", name, req.Query, req.Body)
		}
	}
}

// TestResolveFieldsValidation pins the sibling F4 rule: a valid "fields"
// array (or null) is accepted and stripped, never forwarded; a malformed
// "fields" value (non-array, non-string element, invalid path) is rejected
// with an error naming the tool instead of being silently dropped.
func TestResolveFieldsValidation(t *testing.T) {
	t.Parallel()
	for _, valid := range []any{nil, []string{"name"}, []any{"name", "metadata.kind"}, []any{}} {
		req, err := Resolve("find_code", map[string]any{"query": "x", "fields": valid})
		if err != nil {
			t.Errorf("Resolve(fields=%#v) error = %v, want accepted", valid, err)
			continue
		}
		if _, ok := req.Query["fields"]; ok {
			t.Errorf("Resolve(fields=%#v) forwarded fields into Query", valid)
		}
		if _, ok := req.Body["fields"]; ok {
			t.Errorf("Resolve(fields=%#v) forwarded fields into Body", valid)
		}
	}
	for _, malformed := range []any{42, true, "name", map[string]any{"name": true}, []any{42}, []any{""}, []any{"a..b"}} {
		_, err := Resolve("find_code", map[string]any{"query": "x", "fields": malformed})
		if err == nil {
			t.Errorf("Resolve(fields=%#v) error = nil, want rejection", malformed)
			continue
		}
		if !errors.Is(err, ErrInvalidFields) {
			t.Errorf("Resolve(fields=%#v) error = %v, want ErrInvalidFields", malformed, err)
		}
		if !strings.Contains(err.Error(), "find_code") {
			t.Errorf("Resolve(fields=%#v) error = %v, want it to name the tool", malformed, err)
		}
	}
}

// TestToolDefinitionGoldenShape pins the advertised JSON shape to the
// published contract keys (name, description, inputSchema).
func TestToolDefinitionGoldenShape(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(ToolDefinition{Name: "search_code", Description: "Search", InputSchema: map[string]any{"type": "object"}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"name", "description", "inputSchema"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("marshaled definition %s missing %q", raw, key)
		}
	}
}
