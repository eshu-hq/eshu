// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/sdk/go/factschema/fixturepack"
)

func TestCloudSecurityFindingSchemaConstraintsAndSanitization(t *testing.T) {
	t.Parallel()

	raw, ok := SchemaBytes(FactKindCloudSecurityFinding)
	if !ok {
		t.Fatalf("SchemaBytes(%q) ok = false, want true", FactKindCloudSecurityFinding)
	}
	packed, ok := fixturepack.SchemaFor(FactKindCloudSecurityFinding)
	if !ok {
		t.Fatalf("fixturepack.SchemaFor(%q) ok = false, want true", FactKindCloudSecurityFinding)
	}
	if !bytes.Equal(raw, packed) {
		t.Fatalf("SchemaBytes differs from fixturepack.SchemaFor for %q", FactKindCloudSecurityFinding)
	}
	canonical, err := os.ReadFile(filepath.Join("schema", "cloud_security_finding.v1.schema.json"))
	if err != nil {
		t.Fatalf("os.ReadFile(schema/cloud_security_finding.v1.schema.json) error = %v", err)
	}
	if !bytes.Equal(raw, canonical) {
		t.Fatalf("SchemaBytes differs from canonical schema file")
	}

	var doc struct {
		Properties map[string]struct {
			Enum   []any  `json:"enum"`
			Format string `json:"format"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("json.Unmarshal(schema) error = %v", err)
	}

	wantEnums := map[string][]any{
		"severity_label":  {"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"},
		"record_state":    {"ACTIVE", "ARCHIVED"},
		"category":        {"threat", "posture", "vulnerability", "health", nil},
		"workflow_status": {"NEW", "NOTIFIED", "SUPPRESSED", "RESOLVED", nil},
	}
	for field, want := range wantEnums {
		if got := doc.Properties[field].Enum; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s enum = %#v, want %#v", field, got, want)
		}
	}
	for _, tsField := range []string{"first_seen_at", "last_seen_at"} {
		if got := doc.Properties[tsField].Format; got != "date-time" {
			t.Fatalf("%s format = %q, want date-time", tsField, got)
		}
	}

	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("json.Unmarshal(generic) error = %v", err)
	}
	if found := forbiddenSecurityFindingProperties(generic, ""); len(found) > 0 {
		t.Fatalf("schema declares forbidden sensitive properties: %v", found)
	}

	t.Run("seeded_red", func(t *testing.T) {
		t.Parallel()
		seeded := map[string]any{
			"properties": map[string]any{
				"actor_summary": map[string]any{
					"properties": map[string]any{
						"access_key_id":     map[string]any{"type": "string"},
						"secret_access_key": map[string]any{"type": "string"},
						"raw_payload":       map[string]any{"type": "string"},
					},
				},
			},
		}
		got := forbiddenSecurityFindingProperties(seeded, "")
		want := []string{"actor_summary.raw_payload", "actor_summary.secret_access_key"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seeded forbidden properties = %v, want %v", got, want)
		}
	})
}

func forbiddenSecurityFindingProperties(node map[string]any, path string) []string {
	forbiddenSubstrings := []string{
		"secret",
		"token",
		"password",
		"credential",
		"api_key",
		"private_key",
		"authorization",
		"raw_payload",
		"raw_request",
		"raw_response",
	}
	var found []string
	if props, ok := node["properties"].(map[string]any); ok {
		for name, rawProp := range props {
			lower := strings.ToLower(name)
			for _, bad := range forbiddenSubstrings {
				if strings.Contains(lower, bad) {
					found = append(found, path+name)
					break
				}
			}
			if propMap, ok := rawProp.(map[string]any); ok {
				found = append(found, forbiddenSecurityFindingProperties(propMap, path+name+".")...)
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		found = append(found, forbiddenSecurityFindingProperties(items, path+"[].")...)
	}
	sort.Strings(found)
	return found
}
