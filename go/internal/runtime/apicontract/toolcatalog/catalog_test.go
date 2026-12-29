// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
)

// catalogSweepDisclosurePattern is the regular expression a tool description
// must match when its route refuses scoped tokens. Kept Go/JavaScript-portable
// (no inline (?i) flag); case insensitivity is carried in
// catalogSweepDisclosureFlags and verified by the catalog-sweep
// classification test in eshu-hq/eshu-e2e (extracted with the Auth/MCP E2E
// suites).
const catalogSweepDisclosurePattern = `\b403\b|shared[- ]key|shared ESHU_API_KEY|refused`

// catalogSweepDisclosureFlags is the JavaScript RegExp flag set paired with
// catalogSweepDisclosurePattern.
const catalogSweepDisclosureFlags = "i"

func TestCatalogSweepDisclosurePatternCompiles(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile("(?" + catalogSweepDisclosureFlags + ")" + catalogSweepDisclosurePattern)
	if !re.MatchString("Refused with a 403 for scoped tokens") {
		t.Fatal("disclosure pattern did not match 403 refusal text")
	}
	if !re.MatchString("Shared-key callers only") {
		t.Fatal("disclosure pattern did not match shared-key text")
	}
	if re.MatchString("Runs a Cypher query") {
		t.Fatal("disclosure pattern unexpectedly matched plain tool description")
	}
}

func TestReadOnlyTools(t *testing.T) {
	t.Parallel()
	if got, want := len(ReadOnlyTools()), 221; got != want {
		t.Fatalf("len(ReadOnlyTools()) = %d, want %d", got, want)
	}
}

func TestReadOnlyToolsSnapshotNonEmpty(t *testing.T) {
	t.Parallel()
	tools := ReadOnlyTools()
	if len(tools) == 0 {
		t.Fatal("ReadOnlyTools() returned 0 tools")
	}
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Name == "" || tool.Description == "" || tool.InputSchema == nil {
			t.Fatalf("ReadOnlyTools() contains incomplete tool %+v", tool)
		}
		if seen[tool.Name] {
			t.Fatalf("ReadOnlyTools() contains duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
	}
}

func TestResolveEvidenceContinuityTools(t *testing.T) {
	t.Parallel()
	if _, err := entries(); err != nil {
		t.Fatalf("entries() error = %v", err)
	}
	cases := map[string]string{
		"trace_deployment_chain":                   "POST /api/v0/impact/trace-deployment-chain",
		"list_supply_chain_impact_findings":        "GET /api/v0/supply-chain/impact/findings",
		"explain_supply_chain_impact":              "GET /api/v0/supply-chain/impact/explain",
		"list_secrets_iam_identity_trust_chains":   "GET /api/v0/secrets-iam/identity-trust-chains",
		"plan_developer_change":                    "POST /api/v0/impact/developer-change-plan",
		"compose_replatforming_plan":               "POST /api/v0/replatforming/plans",
		"list_observability_coverage_correlations": "GET /api/v0/observability/coverage/correlations",
		"get_documentation_evidence_packet":        "GET /api/v0/documentation/findings/{finding_id}/evidence-packet",
		"get_capability_catalog":                   "GET /api/v0/capabilities",
		"build_evidence_citation_packet":           "POST /api/v0/evidence/citations",
	}
	for tool, want := range cases {
		entry, ok := byName[tool]
		if !ok {
			t.Fatalf("tool %q missing from embedded toolcatalog snapshot", tool)
		}
		if got := entry.Method + " " + entry.Path; got != want {
			t.Errorf("tool %s route = %q, want %q", tool, got, want)
		}
	}
}

func TestResolveHostedCodeGraphTools(t *testing.T) {
	t.Parallel()
	if _, err := entries(); err != nil {
		t.Fatalf("entries() error = %v", err)
	}

	// Source: eshu-mcp@8568ee6 contracts/tool-registry/v1/tool_definitions.json
	// (git blob 71b75ee3f8140b6fa0e307df2024e255c7c10369). Pinning description
	// and canonical input_schema SHA-256 digests catches any transcription or
	// bound drift in tools.generated.json.
	cases := []struct {
		name             string
		route            string
		bodyKeys         []string
		wantDescSHA256   string
		wantSchemaSHA256 string
	}{
		{
			name:  "detect_changes",
			route: "POST /api/v0/code/detect-changes",
			bodyKeys: []string{
				"base_ref",
				"changed_files",
				"commit_range",
				"include_untracked",
				"limit",
				"max_callers_per_symbol",
				"max_depth",
				"offset",
				"repo_id",
				"staged",
			},
			wantDescSHA256:   "873b2175034fbacde6fbf863a61926d60894d22487d4413c78d5da22dc013e4c",
			wantSchemaSHA256: "3e1bb677b70c2d134553960a6e1dbd8641cf7a0c5db0de08eec47460dd8c91d3",
		},
		{
			name:  "get_repo_map",
			route: "POST /api/v0/code/repo-map",
			bodyKeys: []string{
				"max_bytes",
				"max_clusters",
				"max_hubs",
				"repo_id",
			},
			wantDescSHA256:   "531959831ba30b78d21944b76e131b55725cb81f9cc06827234b40066e51a810",
			wantSchemaSHA256: "687dc1256f050a321c9d3ce3e0a938061f651058fd8c9f440f40b2a2efab2b7d",
		},
	}

	for _, tc := range cases {
		entry, ok := byName[tc.name]
		if !ok {
			t.Fatalf("tool %q missing from embedded toolcatalog snapshot", tc.name)
		}
		if got := entry.Method + " " + entry.Path; got != tc.route {
			t.Errorf("tool %s route = %q, want %q", tc.name, got, tc.route)
		}
		descSum := sha256.Sum256([]byte(entry.Description))
		if got := hex.EncodeToString(descSum[:]); got != tc.wantDescSHA256 {
			t.Errorf("tool %s description sha256 = %s, want %s", tc.name, got, tc.wantDescSHA256)
		}
		if got := canonicalJSONSHA256(t, entry.InputSchema); got != tc.wantSchemaSHA256 {
			t.Errorf("tool %s canonical input_schema sha256 = %s, want %s", tc.name, got, tc.wantSchemaSHA256)
		}
		gotKeys := make([]string, 0, len(entry.BodyKeys))
		for _, bk := range entry.BodyKeys {
			if bk.Key != bk.Arg {
				t.Errorf("tool %s body key %+v has mismatched key/arg", tc.name, bk)
			}
			gotKeys = append(gotKeys, bk.Key)
		}
		if !reflect.DeepEqual(gotKeys, tc.bodyKeys) {
			t.Errorf("tool %s body_keys = %v, want %v", tc.name, gotKeys, tc.bodyKeys)
		}

		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(entry.InputSchema, &schema); err != nil {
			t.Fatalf("tool %s input_schema unmarshal: %v", tc.name, err)
		}
		if _, hasRepoID := schema.Properties["repo_id"]; !hasRepoID {
			t.Errorf("tool %s input_schema missing repo_id property", tc.name)
		}
		if !reflect.DeepEqual(schema.Required, []string{"repo_id"}) {
			t.Errorf("tool %s input_schema required = %v, want [repo_id]", tc.name, schema.Required)
		}
	}
}

func canonicalJSONSHA256(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal input_schema: %v", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(parsed); err != nil {
		t.Fatalf("encode canonical input_schema: %v", err)
	}
	sum := sha256.Sum256(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	return hex.EncodeToString(sum[:])
}
