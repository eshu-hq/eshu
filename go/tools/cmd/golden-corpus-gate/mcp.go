// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/runtime/apicontract"
)

// mcpClient invokes MCP tools over the JSON-RPC endpoint POST /mcp/message, which
// eshu-mcp-server serves standalone (no SSE session required: handleHTTPMessage
// returns the JSON-RPC response synchronously). It is the MCP-side counterpart to
// queryClient: where checkQuery validates the HTTP routes the MCP tools proxy to,
// checkMCPQuery proves the MCP tool layer itself — tool dispatch, route
// resolution, and the response envelope — produces the canonical query shapes
// (#3866 criterion 4).
type mcpClient struct {
	baseURL string
	apiKey  string
	doer    httpDoer
	// shape is the tools/call result shape asked for with ?shape=; empty asks
	// for none and leaves the server default.
	shape string
	id    int
}

func newMCPClient(baseURL, apiKey, shape string) *mcpClient {
	return &mcpClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		shape:   shape,
		doer:    &http.Client{Timeout: 30 * time.Second},
	}
}

type mcpJSONRPCRequest struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int           `json:"id"`
	Method  string        `json:"method"`
	Params  mcpToolParams `json:"params"`
}

type mcpToolParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type mcpJSONRPCResponse struct {
	Result *mcpToolCallResult `json:"result"`
	Error  *mcpRPCError       `json:"error"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolCallResult struct {
	Content           []mcpContentEntry `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent"`
	IsError           bool              `json:"isError"`
}

type mcpContentEntry struct {
	Type     string               `json:"type"`
	Text     string               `json:"text"`
	Resource *mcpEmbeddedResource `json:"resource"`
}

type mcpEmbeddedResource struct {
	MIMEType string `json:"mimeType"`
	Text     string `json:"text"`
}

// messageURL returns the JSON-RPC endpoint, with the result shape the gate was
// told to ask for. An empty shape leaves the URL bare so the server default
// applies.
func (c *mcpClient) messageURL() string {
	if c.shape == "" {
		return c.baseURL + "/mcp/message"
	}
	return c.baseURL + "/mcp/message?shape=" + c.shape
}

// callTool invokes one MCP tool via tools/call and returns the tool's JSON
// payload, preferring structuredContent (the canonical machine-readable copy) and
// then a JSON resource before a legacy text content entry. A transport error, a
// JSON-RPC error, a malformed resource, or a tool-reported isError is returned as
// an error so the caller records a failing required finding.
func (c *mcpClient) callTool(ctx context.Context, name string, args map[string]any, preserveEnvelope bool) ([]byte, error) {
	c.id++
	if args == nil {
		args = map[string]any{}
	}
	reqBody, err := json.Marshal(mcpJSONRPCRequest{
		JSONRPC: "2.0",
		ID:      c.id,
		Method:  "tools/call",
		Params:  mcpToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		return nil, fmt.Errorf("marshal tools/call %s: %w", name, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.messageURL(), bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("build tools/call %s: %w", name, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST tools/call %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("tools/call %s: HTTP %d", name, resp.StatusCode)
	}
	var rpc mcpJSONRPCResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&rpc); err != nil {
		return nil, fmt.Errorf("decode tools/call %s: %w", name, err)
	}
	if rpc.Error != nil {
		return nil, fmt.Errorf("tools/call %s: rpc error %d: %s", name, rpc.Error.Code, rpc.Error.Message)
	}
	if rpc.Result == nil {
		return nil, fmt.Errorf("tools/call %s: response carried no result", name)
	}
	// An explicit structured run must prove the requested wire contract before
	// any payload or expected-refusal fallback can satisfy a required check.
	// Empty/default and dual runs retain their legacy resource/text readers.
	if c.shape == "structured" {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(rpc.Result.StructuredContent, &object); err != nil || object == nil {
			return nil, fmt.Errorf("tools/call %s: requested structured shape requires object structuredContent", name)
		}
		for _, entry := range rpc.Result.Content {
			if entry.Type == "resource" || entry.Resource != nil {
				return nil, fmt.Errorf("tools/call %s: requested structured shape forbids embedded resources", name)
			}
		}
	}
	if rpc.Result.IsError {
		diagnostic, valid := toolErrorDiagnostic(rpc.Result)
		if !valid {
			return nil, fmt.Errorf("tools/call %s: invalid machine-readable error diagnostic", name)
		}
		return nil, &mcpToolRefusal{tool: name, message: diagnostic}
	}
	if len(rpc.Result.StructuredContent) > 0 {
		return maybeUnwrapTruthEnvelope(rpc.Result.StructuredContent, preserveEnvelope), nil
	}
	if resource, found, err := firstJSONResource(rpc.Result.Content); found {
		if err != nil {
			return nil, fmt.Errorf("tools/call %s: %w", name, err)
		}
		return maybeUnwrapTruthEnvelope(resource, preserveEnvelope), nil
	}
	if t := firstText(rpc.Result.Content); t != "" {
		return maybeUnwrapTruthEnvelope([]byte(t), preserveEnvelope), nil
	}
	return nil, fmt.Errorf("tools/call %s: result carried no structuredContent, JSON resource, or text content", name)
}

// mcpToolRefusal separates tool diagnostics from transport and protocol failures.
type mcpToolRefusal struct {
	tool    string
	message string
}

// Error keeps the tool context in a finding; refusal matching uses only message.
func (e *mcpToolRefusal) Error() string {
	return fmt.Sprintf("tools/call %s: tool reported isError; content=%q", e.tool, e.message)
}

// toolErrorDiagnostic reads the authoritative structured error before a human
// summary. An explicitly present malformed error must not match an expected
// refusal through stale text content. Without structured content, a JSON
// resource precedes the legacy text-only dual error fallback.
func toolErrorDiagnostic(result *mcpToolCallResult) (string, bool) {
	raw := result.StructuredContent
	if len(raw) == 0 {
		resource, found, err := firstJSONResource(result.Content)
		if err != nil {
			return "", false
		}
		if !found {
			return firstText(result.Content), true
		}
		raw = resource
	}
	var envelope struct {
		Data  json.RawMessage              `json:"data"`
		Truth json.RawMessage              `json:"truth"`
		Error *querycontract.ErrorEnvelope `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil ||
		len(envelope.Data) == 0 || len(envelope.Truth) == 0 || envelope.Error == nil ||
		strings.TrimSpace(string(envelope.Error.Code)) == "" || strings.TrimSpace(envelope.Error.Message) == "" {
		return "", false
	}
	var truth *querycontract.TruthEnvelope
	if err := json.Unmarshal(envelope.Truth, &truth); err != nil {
		return "", false
	}
	return envelope.Error.Message, true
}

// firstJSONResource reads the evidence-bearing resource instead of a human
// summary and rejects a broken resource before it can be mistaken for success.
func firstJSONResource(entries []mcpContentEntry) ([]byte, bool, error) {
	for _, entry := range entries {
		if entry.Type != "resource" {
			continue
		}
		if entry.Resource == nil {
			return nil, true, fmt.Errorf("resource content block has no resource")
		}
		mimeType := entry.Resource.MIMEType
		if mimeType != "application/json" && mimeType != "application/eshu.envelope+json" {
			return nil, true, fmt.Errorf("unsupported resource MIME type %q", mimeType)
		}
		raw := []byte(entry.Resource.Text)
		if !json.Valid(raw) {
			return nil, true, fmt.Errorf("%s resource contains invalid JSON", mimeType)
		}
		if mimeType == "application/eshu.envelope+json" {
			var envelope map[string]json.RawMessage
			if err := json.Unmarshal(raw, &envelope); err != nil {
				return nil, true, fmt.Errorf("decode canonical resource envelope: %w", err)
			}
			for _, field := range []string{"data", "truth", "error"} {
				if _, ok := envelope[field]; !ok {
					return nil, true, fmt.Errorf("canonical resource envelope lacks %s", field)
				}
			}
		}
		return raw, true, nil
	}
	return nil, false, nil
}

func maybeUnwrapTruthEnvelope(raw []byte, preserveEnvelope bool) []byte {
	if preserveEnvelope {
		return raw
	}
	return unwrapTruthEnvelope(raw)
}

// unwrapTruthEnvelope returns the tool payload to assert the query shape against.
// Eshu MCP tools wrap their payload in a truth envelope {data, truth, error}; the
// canonical query data the snapshot shapes describe lives under "data". When the
// raw bytes are such an envelope, the "data" object is returned; otherwise the raw
// bytes are returned unchanged so a non-enveloped tool still works.
func unwrapTruthEnvelope(raw []byte) []byte {
	var env struct {
		Data  json.RawMessage `json:"data"`
		Truth json.RawMessage `json:"truth"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && len(env.Data) > 0 && len(env.Truth) > 0 {
		return env.Data
	}
	return raw
}

func firstText(entries []mcpContentEntry) string {
	for _, e := range entries {
		if e.Text != "" {
			return e.Text
		}
	}
	return ""
}

// mcpToolName returns the tool to invoke for one snapshot MCP shape key.
//
// The key is normally the tool name verbatim. A trailing "?assert=<slug>" makes
// a SECOND shape for the same tool addressable, which the map otherwise cannot
// hold -- one tool, one key. The HTTP shapes have used exactly this convention
// since #5759 (see "POST /api/v0/cloud/runtime-drift/findings?assert=provider_aws_aggregation");
// this brings MCP in line so a tool that must be asserted against two different
// scopes does not have to pick one.
//
// The suffix never reaches the MCP server. Report keys keep the full key, so
// two shapes for one tool stay distinguishable in the gate output.
func mcpToolName(key string) string {
	name, _, _ := strings.Cut(key, "?")
	return name
}

// checkMCPQuery asserts every MCP query shape in the snapshot by invoking the tool
// live and validating the returned payload against the shape. Each is a required
// B-7(c) finding (Check "mcp:<tool>"), mirroring checkQuery for the HTTP shapes.
func checkMCPQuery(ctx context.Context, c *mcpClient, snap Snapshot, r *Report) error {
	keys := make([]string, 0, len(snap.QueryShapes.MCP))
	for k := range snap.QueryShapes.MCP {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		shape := snap.QueryShapes.MCP[key]
		body, err := c.callTool(ctx, mcpToolName(key), shape.Arguments, shape.Envelope)
		if err != nil {
			var refusal *mcpToolRefusal
			if shape.ExpectedErrorContains != "" && errors.As(err, &refusal) &&
				strings.Contains(refusal.message, shape.ExpectedErrorContains) {
				r.AddCheck("query", "mcp:"+key, true, true,
					fmt.Sprintf("expected MCP refusal contained %q", shape.ExpectedErrorContains))
				continue
			}
			r.AddCheck("query", "mcp:"+key, false, true, err.Error())
			continue
		}
		if shape.ExpectedErrorContains != "" {
			r.AddCheck("query", "mcp:"+key, false, true,
				fmt.Sprintf("expected MCP refusal containing %q but tool succeeded", shape.ExpectedErrorContains))
			continue
		}
		f := EvaluateQueryShape("mcp:"+key, shape, body)
		r.Add(f)
	}
	return nil
}
