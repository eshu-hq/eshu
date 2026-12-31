// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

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

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// MCPClient invokes tools/list and tools/call against a live eshu-mcp HTTP
// endpoint at POST /mcp/message.
type MCPClient struct {
	BaseURL string
	APIKey  string
	Doer    HTTPDoer
	nextID  int
}

// NewMCPClient creates an MCPClient targeting baseURL.
func NewMCPClient(baseURL, apiKey string) *MCPClient {
	return &MCPClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Doer:    &http.Client{Timeout: 30 * time.Second},
	}
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolsListResponse struct {
	Result *struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	} `json:"result"`
	Error *rpcError `json:"error"`
}

type toolCallResponse struct {
	Result *toolCallResult `json:"result"`
	Error  *rpcError       `json:"error"`
}

type toolCallResult struct {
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

type mcpToolRefusalError struct {
	tool    string
	message string
}

func (e *mcpToolRefusalError) Error() string {
	return fmt.Sprintf("tools/call %s: tool returned isError (%s)", e.tool, e.message)
}

func (c *MCPClient) postRPC(ctx context.Context, method string, params any) ([]byte, error) {
	doer := c.Doer
	if doer == nil {
		doer = &http.Client{Timeout: 30 * time.Second}
	}
	c.nextID++
	body, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      c.nextID,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, fmt.Errorf("evaluate: marshal MCP %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/mcp/message", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("evaluate: build MCP %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := doer.Do(req)
	if err != nil {
		return nil, fmt.Errorf("evaluate: POST MCP %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("evaluate: read MCP %s response: %w", method, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("evaluate: MCP %s returned HTTP %d", method, resp.StatusCode)
	}
	return raw, nil
}

// ListTools calls tools/list and returns the advertised MCP tool names.
func (c *MCPClient) ListTools(ctx context.Context) ([]string, error) {
	raw, err := c.postRPC(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var resp toolsListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("evaluate: decode MCP tools/list: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("evaluate: MCP tools/list rpc error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	if resp.Result == nil {
		return nil, errors.New("evaluate: MCP tools/list returned nil result")
	}
	names := make([]string, 0, len(resp.Result.Tools))
	for _, tool := range resp.Result.Tools {
		if tool.Name != "" {
			names = append(names, tool.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// CallTool invokes tools/call for name with args and returns the JSON payload
// (unwrapping {data, truth, error} when preserveEnvelope is false).
func (c *MCPClient) CallTool(ctx context.Context, name string, args map[string]any, preserveEnvelope bool) ([]byte, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.postRPC(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return nil, err
	}
	var resp toolCallResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("evaluate: decode MCP tools/call %s: %w", name, err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("evaluate: MCP tools/call %s rpc error %d: %s", name, resp.Error.Code, resp.Error.Message)
	}
	if resp.Result == nil {
		return nil, fmt.Errorf("evaluate: MCP tools/call %s returned nil result", name)
	}
	if resp.Result.IsError {
		return nil, &mcpToolRefusalError{tool: name, message: extractErrorText(resp.Result)}
	}
	if len(resp.Result.StructuredContent) > 0 {
		return unwrapIfRequested(resp.Result.StructuredContent, preserveEnvelope), nil
	}
	for _, entry := range resp.Result.Content {
		if entry.Type == "resource" && entry.Resource != nil && json.Valid([]byte(entry.Resource.Text)) {
			return unwrapIfRequested([]byte(entry.Resource.Text), preserveEnvelope), nil
		}
	}
	for _, entry := range resp.Result.Content {
		if entry.Text != "" {
			return unwrapIfRequested([]byte(entry.Text), preserveEnvelope), nil
		}
	}
	return nil, fmt.Errorf("evaluate: MCP tools/call %s returned no payload content", name)
}

// CheckMCP verifies tools/list returns a populated tool catalog (including
// every tool referenced by snap.QueryShapes.MCP) and asserts every MCP query
// shape via goldengate.EvaluateQueryShape.
func CheckMCP(ctx context.Context, client *MCPClient, snap gg.Snapshot, report *gg.Report) error {
	tools, err := client.ListTools(ctx)
	if err != nil {
		report.AddCheck("query", "mcp:tools/list", false, true, err.Error())
		return nil
	}
	toolSet := make(map[string]struct{}, len(tools))
	for _, name := range tools {
		toolSet[name] = struct{}{}
	}
	report.AddCheck("query", "mcp:tools/list", len(tools) > 0, true,
		fmt.Sprintf("advertised %d MCP tool(s)", len(tools)))

	keys := make([]string, 0, len(snap.QueryShapes.MCP))
	for k := range snap.QueryShapes.MCP {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		shape := snap.QueryShapes.MCP[key]
		toolName, _, _ := strings.Cut(key, "?")
		if _, advertised := toolSet[toolName]; !advertised {
			report.AddCheck("query", "mcp:"+key, false, true,
				fmt.Sprintf("tool %q not advertised in tools/list", toolName))
			continue
		}
		body, callErr := client.CallTool(ctx, toolName, shape.Arguments, shape.Envelope)
		if callErr != nil {
			var refusal *mcpToolRefusalError
			if shape.ExpectedErrorContains != "" && errors.As(callErr, &refusal) &&
				strings.Contains(refusal.message, shape.ExpectedErrorContains) {
				report.AddCheck("query", "mcp:"+key, true, true,
					fmt.Sprintf("expected MCP refusal contained %q", shape.ExpectedErrorContains))
				continue
			}
			report.AddCheck("query", "mcp:"+key, false, true, callErr.Error())
			continue
		}
		if shape.ExpectedErrorContains != "" {
			report.AddCheck("query", "mcp:"+key, false, true,
				fmt.Sprintf("expected MCP refusal containing %q but tool succeeded", shape.ExpectedErrorContains))
			continue
		}
		report.Add(gg.EvaluateQueryShape("mcp:"+key, shape, body))
	}
	return nil
}

func unwrapIfRequested(raw []byte, preserveEnvelope bool) []byte {
	if preserveEnvelope {
		return raw
	}
	var env struct {
		Data  json.RawMessage `json:"data"`
		Truth json.RawMessage `json:"truth"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && len(env.Data) > 0 && len(env.Truth) > 0 {
		return env.Data
	}
	return raw
}

func extractErrorText(res *toolCallResult) string {
	if len(res.StructuredContent) > 0 {
		return string(res.StructuredContent)
	}
	for _, entry := range res.Content {
		if entry.Text != "" {
			return entry.Text
		}
		if entry.Resource != nil && entry.Resource.Text != "" {
			return entry.Resource.Text
		}
	}
	return "unknown tool error"
}
