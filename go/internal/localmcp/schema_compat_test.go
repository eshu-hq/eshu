// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
)

type hostedToolCatalog struct {
	Tools []hostedToolEntry `json:"tools"`
}

type hostedToolEntry struct {
	Name        string         `json:"name"`
	InputSchema map[string]any `json:"input_schema"`
}

func TestHostedCompatibleSchemasAreStrictSubsets(t *testing.T) {
	t.Parallel()

	catalogPath := filepath.Join("..", "apicontract", "toolcatalog", "tools.generated.json")
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", catalogPath, err)
	}
	var catalog hostedToolCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatalf("Unmarshal(%s) error = %v", catalogPath, err)
	}

	hostedByName := make(map[string]hostedToolEntry, len(catalog.Tools))
	for _, entry := range catalog.Tools {
		hostedByName[entry.Name] = entry
	}

	hostedCompatible := []string{
		ToolFindSymbol,
		ToolFindDeadCode,
		ToolFindFunctionCallChain,
		ToolGetIndexStatus,
	}
	for _, name := range hostedCompatible {
		t.Run(name, func(t *testing.T) {
			hosted, ok := hostedByName[name]
			if !ok {
				t.Fatalf("hosted catalog missing %q", name)
			}
			local, ok := LookupTool(name)
			if !ok {
				t.Fatalf("local catalog missing %q", name)
			}

			// Normalize local schema through JSON so int vs float64 and []string vs []any match hosted JSON.
			localSchema := normalizeSchemaJSON(t, local.InputSchema)
			hostedSchema := hosted.InputSchema

			if localSchema["type"] != hostedSchema["type"] {
				t.Fatalf("schema type = %v, want %v", localSchema["type"], hostedSchema["type"])
			}

			localReq := toStringSlice(t, localSchema["required"])
			hostedReq := toStringSlice(t, hostedSchema["required"])
			slices.Sort(localReq)
			slices.Sort(hostedReq)
			if !slices.Equal(localReq, hostedReq) {
				t.Fatalf("required = %v, want exact match with hosted %v", localReq, hostedReq)
			}

			localProps, _ := localSchema["properties"].(map[string]any)
			hostedProps, _ := hostedSchema["properties"].(map[string]any)
			if len(localProps) == 0 {
				t.Fatalf("local schema for %s has no properties", name)
			}

			for propName, rawLocalProp := range localProps {
				rawHostedProp, exists := hostedProps[propName]
				if !exists {
					t.Errorf("property %q exists in local %s schema but not in hosted tools.generated.json", propName, name)
					continue
				}
				localProp := rawLocalProp.(map[string]any)
				hostedProp := rawHostedProp.(map[string]any)

				for _, key := range []string{"type", "enum", "minimum", "maximum", "maxItems", "default"} {
					if !reflect.DeepEqual(localProp[key], hostedProp[key]) {
						t.Errorf("%s.%s.%s = %#v, want hosted %#v", name, propName, key, localProp[key], hostedProp[key])
					}
				}
				if localProp["type"] == "array" {
					localItems, _ := localProp["items"].(map[string]any)
					hostedItems, _ := hostedProp["items"].(map[string]any)
					if localItems["type"] != hostedItems["type"] {
						t.Errorf("%s.%s.items.type = %#v, want hosted %#v", name, propName, localItems["type"], hostedItems["type"])
					}
				}
			}
		})
	}
}

func TestUnsupportedHostedParametersReturnInvalidArgument(t *testing.T) {
	t.Parallel()

	exec := &stubExecutor{
		fn: func(_ context.Context, toolName string, _ map[string]any) (apicontract.ResponseEnvelope, error) {
			t.Fatalf("executor should not be called when unsupported hosted param is passed to %s", toolName)
			return apicontract.ResponseEnvelope{}, nil
		},
	}

	srv := NewServer(exec, WithLogger(slog.New(slog.NewJSONHandler(io.Discard, nil))))

	cases := []struct {
		tool string
		args map[string]any
	}{
		{
			tool: ToolFindSymbol,
			args: map[string]any{"symbol": "Foo", "repo_id": "org/repo"},
		},
		{
			tool: ToolFindDeadCode,
			args: map[string]any{"repo_id": "org/repo"},
		},
		{
			tool: ToolFindFunctionCallChain,
			args: map[string]any{"start": "A", "end": "B", "cross_repo": true},
		},
		{
			tool: ToolGetIndexStatus,
			args: map[string]any{"repo_id": "org/repo"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			reqLine := mustMarshalJSON(t, JSONRPCRequest{
				JSONRPC: JSONRPCVersion,
				ID:      json.RawMessage("1"),
				Method:  "tools/call",
				Params: mustMarshalRaw(t, ToolsCallParams{
					Name:      tc.tool,
					Arguments: tc.args,
				}),
			})
			var out bytes.Buffer
			if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(reqLine, '\n')), &out); err != nil {
				t.Fatalf("ServeStdio() error = %v", err)
			}

			var resp JSONRPCResponse
			if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
				t.Fatalf("Unmarshal response error = %v", err)
			}
			if resp.Error != nil {
				t.Fatalf("unexpected JSON-RPC transport error: %+v", resp.Error)
			}
			resMap := resp.Result.(map[string]any)
			if isErr, _ := resMap["isError"].(bool); !isErr {
				t.Fatalf("expected isError=true for unsupported hosted param in %s, got %+v", tc.tool, resMap)
			}
			sc := resMap["structuredContent"].(map[string]any)
			errObj := sc["error"].(map[string]any)
			if errObj["code"] != string(apicontract.ErrorCodeInvalidArgument) {
				t.Fatalf("error code = %v, want %s", errObj["code"], apicontract.ErrorCodeInvalidArgument)
			}
		})
	}
}

func normalizeSchemaJSON(t *testing.T, schema map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("json.Marshal(schema) error = %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json.Unmarshal(schema) error = %v", err)
	}
	return out
}

func toStringSlice(t *testing.T, v any) []string {
	t.Helper()
	if v == nil {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("expected []any, got %T", v)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(string))
	}
	return out
}
