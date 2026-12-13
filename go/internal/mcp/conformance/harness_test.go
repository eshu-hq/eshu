// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// backendCall is one request the MCP server forwarded to the query API.
type backendCall struct {
	Method string
	Path   string
}

// recordingBackend stands in for the query API: it records every forwarded
// request and answers with the body reply returns for it.
type recordingBackend struct {
	mu    sync.Mutex
	calls []backendCall
	reply func(r *http.Request) (int, []byte)
}

func (b *recordingBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	b.calls = append(b.calls, backendCall{Method: r.Method, Path: r.URL.Path})
	b.mu.Unlock()
	status, body := http.StatusOK, []byte(`{"data":{},"truth":null,"error":null}`)
	if b.reply != nil {
		status, body = b.reply(r)
	}
	w.Header().Set("Content-Type", querycontract.EnvelopeMIMEType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// drain returns and clears the recorded calls.
func (b *recordingBackend) drain() []backendCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.calls
	b.calls = nil
	return out
}

// harness is a real mcp.Server transport over a recording backend.
type harness struct {
	backend *recordingBackend
	handler http.Handler
}

func newHarness(t *testing.T, opts ...mcp.ServerOption) *harness {
	t.Helper()
	backend := &recordingBackend{}
	server := mcp.NewServer(backend, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
	return &harness{backend: backend, handler: server.Handler(nil)}
}

// rpc posts one JSON-RPC request to POST /mcp/message and returns the raw
// response body and the decoded response object.
func (h *harness) rpc(t *testing.T, method string, params any) ([]byte, map[string]any) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatalf("marshal %s params: %v", method, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp/message", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	body := rec.Body.Bytes()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("%s response is not JSON (status %d): %v: %.200s", method, rec.Code, err, body)
	}
	return body, decoded
}

// callTool runs tools/call and returns the raw response bytes and result.
func (h *harness) callTool(t *testing.T, name string, args map[string]any) ([]byte, map[string]any) {
	t.Helper()
	body, decoded := h.rpc(t, "tools/call", map[string]any{"name": name, "arguments": args})
	result, _ := decoded["result"].(map[string]any)
	return body, result
}

// selectorSeeds supplies the one-of selector a tool validates in code rather
// than in its schema's required list, so route measurement reaches the
// backend. Keys are tool names; each value is merged over requiredArgs.
var selectorSeeds = map[string]map[string]any{
	"get_repo_summary":                  {"repo_id": "conformance"},
	"get_service_intelligence_report":   {"service_name": "conformance"},
	"get_service_story":                 {"service_name": "conformance"},
	"investigate_service":               {"service_name": "conformance"},
	"list_service_api_endpoints":        {"service_name": "conformance"},
	"list_service_downstream_consumers": {"service_name": "conformance"},
}

// toolArgs is requiredArgs plus the tool's selector seed.
func toolArgs(name string, schema map[string]any) map[string]any {
	args := requiredArgs(schema)
	for key, value := range selectorSeeds[name] {
		args[key] = value
	}
	return args
}

// requiredArgs synthesizes the smallest argument set that satisfies a tool's
// top-level required list, so the server resolves the tool's route.
func requiredArgs(schema map[string]any) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	args := map[string]any{}
	for _, raw := range required {
		name, _ := raw.(string)
		prop, _ := props[name].(map[string]any)
		args[name] = sampleValue(prop)
	}
	return args
}

// sampleValue returns a value valid for a simple property schema.
func sampleValue(prop map[string]any) any {
	if values, ok := prop["enum"].([]any); ok && len(values) > 0 {
		return values[0]
	}
	switch prop["type"] {
	case "integer", "number":
		if minimum, ok := asNumber(prop["minimum"]); ok {
			return minimum
		}
		return 1
	case "boolean":
		return false
	case "array":
		items, _ := prop["items"].(map[string]any)
		return []any{sampleValue(items)}
	case "object":
		return map[string]any{}
	default:
		return "conformance"
	}
}

// jsonSchema returns a tool's input schema decoded from its JSON form, so Go
// literal types ([]string, int) read the way a client sees them.
func jsonSchema(t *testing.T, tool mcp.ToolDefinition) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("%s: marshal inputSchema: %v", tool.Name, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(encoded, &schema); err != nil {
		t.Fatalf("%s: inputSchema is not a JSON object: %v", tool.Name, err)
	}
	return schema
}

// asNumber reads an int or float64 schema keyword.
func asNumber(raw any) (float64, bool) {
	switch v := raw.(type) {
	case int:
		return float64(v), true
	case float64:
		return v, true
	default:
		return 0, false
	}
}
