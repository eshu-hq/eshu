// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	"github.com/eshu-hq/eshu/go/internal/buildinfo"
)

// QueryExecutor executes a validated local code-graph tool call and returns a
// canonical Eshu ResponseEnvelope.
type QueryExecutor interface {
	Execute(ctx context.Context, toolName string, args map[string]any) (apicontract.ResponseEnvelope, error)
}

// AutoIndexer refreshes the local SQLite code-graph index on demand before
// answering tool calls.
type AutoIndexer interface {
	EnsureFresh(ctx context.Context) error
}

// Option configures a Server created by NewServer.
type Option func(*Server)

// WithSurface selects the tool advertisement surface (default: core_router).
func WithSurface(surface Surface) Option {
	return func(s *Server) {
		if surface != "" {
			s.surface = surface
		}
	}
}

// WithShape selects the MCP tools/call wire shape (default: structured).
func WithShape(shape resultshape.Mode) Option {
	return func(s *Server) {
		if shape != "" {
			s.shape = shape
		}
	}
}

// WithCompact toggles terse single-line text summaries and compact JSON
// serialization (default: true).
func WithCompact(compact bool) Option {
	return func(s *Server) {
		s.compact = compact
	}
}

// WithByteBudget overrides the hard response byte budget (default: 65536).
func WithByteBudget(budgetBytes int) Option {
	return func(s *Server) {
		if budgetBytes > 0 {
			s.byteBudget = budgetBytes
		}
	}
}

// WithAutoIndexer attaches an optional index refresher called before domain
// tool execution.
func WithAutoIndexer(indexer AutoIndexer) Option {
	return func(s *Server) {
		s.autoIndexer = indexer
	}
}

// WithLogger configures the structured stderr logger.
func WithLogger(logger *slog.Logger) Option {
	return func(s *Server) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithServerInfo overrides the MCP server name and version advertised in
// initialize responses.
func WithServerInfo(name, version string) Option {
	return func(s *Server) {
		if strings.TrimSpace(name) != "" {
			s.serverName = strings.TrimSpace(name)
		}
		if strings.TrimSpace(version) != "" {
			s.serverVersion = strings.TrimSpace(version)
		}
	}
}

// Server serves newline-delimited JSON-RPC 2.0 MCP traffic over stdio.
type Server struct {
	exec          QueryExecutor
	autoIndexer   AutoIndexer
	surface       Surface
	shape         resultshape.Mode
	compact       bool
	byteBudget    int
	logger        *slog.Logger
	serverName    string
	serverVersion string
	instructions  string
	metrics       *metricsRecorder
}

// NewServer constructs a stdio-only local MCP server with token-frugal
// coding-agent defaults (core_router, structured shape, compact=true, 64 KiB
// hard response byte budget, stderr-only slog logging).
func NewServer(exec QueryExecutor, opts ...Option) *Server {
	s := &Server{
		exec:          exec,
		surface:       SurfaceCoreRouter,
		shape:         resultshape.Structured,
		compact:       true,
		byteBudget:    DefaultResponseByteBudget,
		logger:        slog.New(slog.NewJSONHandler(os.Stderr, nil)),
		serverName:    "eshu-local-mcp",
		serverVersion: buildinfo.AppVersion(),
		instructions:  DefaultServerInstructions,
		metrics:       newMetricsRecorder(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// MetricsSnapshot returns a thread-safe snapshot of query latency and budget
// cut telemetry.
func (s *Server) MetricsSnapshot() MetricsSnapshot {
	return s.metrics.snapshot()
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests from in and writes
// JSON-RPC 2.0 responses exclusively to out until EOF or context cancellation.
// Frames exceeding MaxLineBytes are drained safely, answered with a JSON-RPC
// -32700 Parse error, and do not terminate the session.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 64*1024)

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("serve stdio canceled: %w", err)
		}

		rawLine, tooLong, eof, err := readBoundedLine(reader, MaxLineBytes)
		if err != nil {
			return fmt.Errorf("read stdio json-rpc stream: %w", err)
		}

		if tooLong {
			s.logger.WarnContext(ctx, "json-rpc frame exceeds max line size",
				slog.Int("max_line_bytes", MaxLineBytes),
			)
			resp := JSONRPCResponse{
				JSONRPC: JSONRPCVersion,
				ID:      json.RawMessage("null"),
				Error: &JSONRPCError{
					Code:    ErrCodeParse,
					Message: fmt.Sprintf("JSON-RPC request line exceeds maximum size of %d bytes", MaxLineBytes),
				},
			}
			if err := writeJSONRPCLine(out, resp); err != nil {
				return fmt.Errorf("write json-rpc response: %w", err)
			}
			if eof {
				return nil
			}
			continue
		}

		line := bytes.TrimSpace(rawLine)
		if len(line) > 0 {
			resp, shouldReply := s.handleLine(ctx, line)
			if shouldReply {
				if err := writeJSONRPCLine(out, resp); err != nil {
					return fmt.Errorf("write json-rpc response: %w", err)
				}
			}
		}

		if eof {
			return nil
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) (JSONRPCResponse, bool) {
	var req JSONRPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.logger.WarnContext(ctx, "json-rpc parse error", slog.String("error", err.Error()))
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage("null"),
			Error: &JSONRPCError{
				Code:    ErrCodeParse,
				Message: "invalid JSON-RPC payload",
			},
		}, true
	}

	if req.JSONRPC != JSONRPCVersion || strings.TrimSpace(req.Method) == "" {
		if req.IsNotification() {
			return JSONRPCResponse{}, false
		}
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Error: &JSONRPCError{
				Code:    ErrCodeInvalidRequest,
				Message: "invalid JSON-RPC 2.0 request",
			},
		}, true
	}

	return s.dispatch(ctx, req)
}

func (s *Server) dispatch(ctx context.Context, req JSONRPCRequest) (JSONRPCResponse, bool) {
	switch req.Method {
	case "initialize":
		return s.handleInitialize(req), true
	case "notifications/initialized":
		s.logger.InfoContext(ctx, "mcp client initialized")
		return JSONRPCResponse{}, false
	case "ping":
		if req.IsNotification() {
			return JSONRPCResponse{}, false
		}
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Result:  map[string]any{},
		}, true
	case "tools/list":
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Result:  ToolsListResult{Tools: AdvertisedTools(s.surface)},
		}, true
	case "tools/call":
		return s.handleToolsCall(ctx, req), true
	default:
		if req.IsNotification() {
			s.logger.DebugContext(ctx, "ignoring unknown notification", slog.String("method", req.Method))
			return JSONRPCResponse{}, false
		}
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Error: &JSONRPCError{
				Code:    ErrCodeMethodNotFound,
				Message: fmt.Sprintf("method not found: %s", req.Method),
			},
		}, true
	}
}

func (s *Server) handleInitialize(req JSONRPCRequest) JSONRPCResponse {
	var params InitializeParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return JSONRPCResponse{
				JSONRPC: JSONRPCVersion,
				ID:      req.ID,
				Error: &JSONRPCError{
					Code:    ErrCodeInvalidParams,
					Message: "invalid initialize params",
				},
			}
		}
	}

	version := NegotiateProtocolVersion(params.ProtocolVersion)
	return JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      req.ID,
		Result: InitializeResult{
			ProtocolVersion: version,
			Capabilities: ServerCapabilities{
				Tools: &ToolsCapability{ListChanged: false},
			},
			ServerInfo: ImplementationInfo{
				Name:    s.serverName,
				Version: s.serverVersion,
			},
			Instructions: s.instructions,
		},
	}
}

func (s *Server) handleToolsCall(ctx context.Context, req JSONRPCRequest) JSONRPCResponse {
	var params ToolsCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Error: &JSONRPCError{
				Code:    ErrCodeInvalidParams,
				Message: "invalid tools/call params",
			},
		}
	}
	if strings.TrimSpace(params.Name) == "" {
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Error: &JSONRPCError{
				Code:    ErrCodeInvalidParams,
				Message: "tools/call requires a non-empty tool name",
			},
		}
	}
	args := params.Arguments
	if args == nil {
		args = map[string]any{}
	}

	result, err := s.executeTool(ctx, strings.TrimSpace(params.Name), args)
	if err != nil {
		return JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			ID:      req.ID,
			Error: &JSONRPCError{
				Code:    ErrCodeInternal,
				Message: err.Error(),
			},
		}
	}
	return JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      req.ID,
		Result:  result,
	}
}

func (s *Server) executeTool(ctx context.Context, toolName string, args map[string]any) (ToolResult, error) {
	started := time.Now()
	targetName := toolName
	targetArgs := args

	if toolName == ToolCallTool {
		callDef, _ := LookupTool(ToolCallTool)
		if err := ValidateToolArgs(callDef, args); err != nil {
			return s.finishToolCall(ctx, toolName, started, invalidArgumentEnvelope(toolName, err.Error()))
		}
		var err error
		targetName, targetArgs, err = ExtractCallToolTarget(args)
		if err != nil {
			return s.finishToolCall(ctx, toolName, started, invalidArgumentEnvelope(toolName, err.Error()))
		}
	}

	def, ok := LookupTool(targetName)
	if !ok {
		return s.finishToolCall(ctx, targetName, started, invalidArgumentEnvelope(targetName, fmt.Sprintf("unknown local tool %q", targetName)))
	}
	if err := ValidateToolArgs(def, targetArgs); err != nil {
		return s.finishToolCall(ctx, targetName, started, invalidArgumentEnvelope(targetName, err.Error()))
	}

	if targetName == ToolFindTool {
		return s.finishToolCall(ctx, targetName, started, HandleFindTool(targetArgs))
	}

	if s.autoIndexer != nil {
		err := s.autoIndexer.EnsureFresh(ctx)
		s.metrics.recordAutoIndex(err)
		if err != nil {
			s.logger.WarnContext(ctx, "auto-index failed before tool call",
				slog.String("tool", targetName),
				slog.String("error", err.Error()),
			)
			return s.finishToolCall(ctx, targetName, started, errorEnvelope(
				targetName,
				apicontract.ErrorCodeBackendUnavailable,
				fmt.Sprintf("local auto-index failed: %s", err.Error()),
			))
		}
	}

	if s.exec == nil {
		return s.finishToolCall(ctx, targetName, started, errorEnvelope(
			targetName,
			apicontract.ErrorCodeBackendUnavailable,
			"local query executor is not configured",
		))
	}

	env, err := s.exec.Execute(ctx, targetName, targetArgs)
	if err != nil {
		if env.Error != nil {
			if env.Truth == nil {
				env.Truth = &apicontract.TruthEnvelope{
					Level:      apicontract.TruthLevelFallback,
					Capability: "localgraph." + targetName,
					Profile:    apicontract.ProfileLocalLightweight,
					Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessUnavailable},
					Reason:     env.Error.Message,
				}
			}
			return s.finishToolCall(ctx, targetName, started, env)
		}
		return s.finishToolCall(ctx, targetName, started, errorEnvelope(
			targetName,
			apicontract.ErrorCodeInternalError,
			err.Error(),
		))
	}
	return s.finishToolCall(ctx, targetName, started, env)
}

func (s *Server) finishToolCall(
	ctx context.Context,
	toolName string,
	started time.Time,
	env apicontract.ResponseEnvelope,
) (ToolResult, error) {
	result, budgetCut, finalBytes, err := RenderEnvelope(toolName, env, RenderOptions{
		Shape:      s.shape,
		Compact:    s.compact,
		ByteBudget: s.byteBudget,
	})
	if err != nil {
		return ToolResult{}, fmt.Errorf("render tool %s: %w", toolName, err)
	}

	elapsed := time.Since(started)
	s.metrics.recordCall(toolName, elapsed, result.IsError, budgetCut)
	s.logger.InfoContext(ctx, "mcp tool call completed",
		slog.String("tool", toolName),
		slog.String("shape", string(s.shape)),
		slog.Bool("compact", s.compact),
		slog.Bool("is_error", result.IsError),
		slog.Bool("budget_cut", budgetCut),
		slog.Int("response_bytes", finalBytes),
		slog.Int64("duration_ms", elapsed.Milliseconds()),
	)
	return result, nil
}

func invalidArgumentEnvelope(toolName, message string) apicontract.ResponseEnvelope {
	return errorEnvelope(toolName, apicontract.ErrorCodeInvalidArgument, message)
}

func errorEnvelope(toolName string, code apicontract.ErrorCode, message string) apicontract.ResponseEnvelope {
	return apicontract.ResponseEnvelope{
		Truth: &apicontract.TruthEnvelope{
			Level:      apicontract.TruthLevelFallback,
			Capability: "localgraph." + toolName,
			Profile:    apicontract.ProfileLocalLightweight,
			Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessUnavailable},
			Reason:     message,
		},
		Error: &apicontract.ErrorEnvelope{
			Code:       code,
			Capability: "localgraph." + toolName,
			Message:    message,
		},
	}
}

func writeJSONRPCLine(out io.Writer, resp JSONRPCResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("marshal json-rpc response: %w", err)
	}
	raw = append(raw, '\n')
	if _, err := out.Write(raw); err != nil {
		return fmt.Errorf("write json-rpc frame: %w", err)
	}
	return nil
}
