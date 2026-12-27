// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// JSON-RPC 2.0 protocol and standard error codes.
const (
	JSONRPCVersion = "2.0"

	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603
)

// Supported MCP protocol revisions negotiated during initialize.
const (
	ProtocolVersion20241105 = "2024-11-05"
	ProtocolVersion20250618 = "2025-06-18"
	DefaultProtocolVersion  = ProtocolVersion20250618
)

// MaxLineBytes bounds a single newline-delimited JSON-RPC request frame (4 MiB).
const MaxLineBytes = 4 * 1024 * 1024

// DefaultServerInstructions gives coding agents concise guidance on the local
// SQLite code-graph workflow.
const DefaultServerInstructions = "Local embedded SQLite code-graph MCP server. " +
	"Start with detect_changes for git-diff blast radius or get_repo_map for a compact codebase overview. " +
	"Use find_symbol, get_callers, get_callees, find_function_call_chain, and find_dead_code for targeted code navigation. " +
	"Use find_tool and call_tool to discover and invoke additional tools such as get_index_status."

// NegotiateProtocolVersion selects a supported MCP protocol version for the
// client's requested revision.
func NegotiateProtocolVersion(requested string) string {
	switch requested {
	case ProtocolVersion20241105:
		return ProtocolVersion20241105
	case ProtocolVersion20250618:
		return ProtocolVersion20250618
	default:
		return DefaultProtocolVersion
	}
}

// JSONRPCRequest is one inbound JSON-RPC 2.0 request or notification.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the request has no ID and expects no reply.
func (r JSONRPCRequest) IsNotification() bool {
	return len(r.ID) == 0
}

// JSONRPCResponse is one outbound JSON-RPC 2.0 response frame.
type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

// JSONRPCError carries a standard JSON-RPC 2.0 error payload.
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ImplementationInfo identifies an MCP client or server implementation.
type ImplementationInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeParams is the payload of the MCP initialize request.
type InitializeParams struct {
	ProtocolVersion string              `json:"protocolVersion"`
	ClientInfo      *ImplementationInfo `json:"clientInfo,omitempty"`
	Capabilities    map[string]any      `json:"capabilities,omitempty"`
}

// ToolsCapability describes server tool advertisement capabilities.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// ServerCapabilities declares the MCP capabilities supported by localmcp.
type ServerCapabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// InitializeResult is returned in response to an MCP initialize request.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ImplementationInfo `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// ToolDefinition describes one MCP tool exposed by localmcp.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolsListResult is returned by tools/list.
type ToolsListResult struct {
	Tools []ToolDefinition `json:"tools"`
}

// ToolsCallParams is the payload of tools/call.
type ToolsCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// EmbeddedResource carries an inline MCP resource content block.
type EmbeddedResource struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType"`
	Text     string `json:"text"`
}

// ContentBlock represents one MCP tools/call content entry.
type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	Resource *EmbeddedResource `json:"resource,omitempty"`
}

// ToolResult is the MCP tools/call result payload.
type ToolResult struct {
	Content           []ContentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

// readBoundedLine reads one newline-delimited frame from r up to maxBytes
// payload bytes (excluding trailing CR/LF). When a line exceeds maxBytes, the
// remainder of that line is drained through the next newline (or EOF) and
// tooLong is returned as true so callers can emit a JSON-RPC parse error and
// continue serving subsequent frames without aborting the stdio session.
func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, tooLong bool, eof bool, err error) {
	var buf []byte
	for {
		frag, readErr := r.ReadSlice('\n')
		if !tooLong {
			chunk := frag
			if readErr == nil {
				if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
					chunk = chunk[:len(chunk)-1]
				}
				if len(chunk) > 0 && chunk[len(chunk)-1] == '\r' {
					chunk = chunk[:len(chunk)-1]
				}
			}
			if len(buf)+len(chunk) > maxBytes {
				tooLong = true
				buf = nil
			} else if len(chunk) > 0 {
				buf = append(buf, chunk...)
			}
		}

		if readErr == nil {
			return buf, tooLong, false, nil
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(readErr, io.EOF) {
			return buf, tooLong, true, nil
		}
		return nil, false, false, fmt.Errorf("read stdio line: %w", readErr)
	}
}
