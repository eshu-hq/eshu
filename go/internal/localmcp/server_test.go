// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
)

type stubExecutor struct {
	fn func(ctx context.Context, toolName string, args map[string]any) (apicontract.ResponseEnvelope, error)
}

func (s *stubExecutor) Execute(ctx context.Context, toolName string, args map[string]any) (apicontract.ResponseEnvelope, error) {
	return s.fn(ctx, toolName, args)
}

type stubAutoIndexer struct {
	calls int
	err   error
}

func (a *stubAutoIndexer) EnsureFresh(_ context.Context) error {
	a.calls++
	return a.err
}

func TestServeStdioLifecycleAndProtocolNegotiation(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	srv := NewServer(nil, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	var in bytes.Buffer
	writeReq := func(req JSONRPCRequest) {
		in.Write(mustMarshalJSON(t, req))
		in.WriteByte('\n')
	}

	writeReq(JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "initialize",
		Params:  mustMarshalRaw(t, InitializeParams{ProtocolVersion: ProtocolVersion20241105}),
	})
	writeReq(JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "initialize",
		Params:  mustMarshalRaw(t, InitializeParams{ProtocolVersion: ProtocolVersion20250618}),
	})
	writeReq(JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		Method:  "notifications/initialized",
	})
	writeReq(JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("3"),
		Method:  "ping",
	})

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), &in, &out); err != nil {
		t.Fatalf("ServeStdio() error = %v", err)
	}

	responses := readAllResponses(t, &out)
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3 (notifications/initialized must not reply)", len(responses))
	}

	init1 := responses[0].Result.(map[string]any)
	if init1["protocolVersion"] != ProtocolVersion20241105 {
		t.Errorf("init1 protocolVersion = %v, want %s", init1["protocolVersion"], ProtocolVersion20241105)
	}
	if instr, _ := init1["instructions"].(string); !strings.Contains(instr, "detect_changes") {
		t.Errorf("expected concise coding-agent instructions mentioning detect_changes, got %q", instr)
	}

	init2 := responses[1].Result.(map[string]any)
	if init2["protocolVersion"] != ProtocolVersion20250618 {
		t.Errorf("init2 protocolVersion = %v, want %s", init2["protocolVersion"], ProtocolVersion20250618)
	}

	if responses[2].Error != nil {
		t.Fatalf("ping returned error: %+v", responses[2].Error)
	}

	// Stdout purity: logs went to stderr logger, not stdout.
	if !strings.Contains(logBuf.String(), "mcp client initialized") {
		t.Errorf("expected slog entry in stderr buffer, got %q", logBuf.String())
	}
}

func TestToolsListAcrossSurfaces(t *testing.T) {
	t.Parallel()

	cases := []struct {
		surface Surface
		want    []string
	}{
		{
			surface: SurfaceCoreRouter,
			want: []string{
				ToolDetectChanges,
				ToolGetRepoMap,
				ToolFindSymbol,
				ToolGetCallers,
				ToolGetCallees,
				ToolFindFunctionCallChain,
				ToolFindDeadCode,
				ToolFindTool,
				ToolCallTool,
			},
		},
		{
			surface: SurfaceRouter,
			want:    []string{ToolFindTool, ToolCallTool},
		},
		{
			surface: SurfaceFull,
			want: []string{
				ToolDetectChanges,
				ToolGetRepoMap,
				ToolFindSymbol,
				ToolGetCallers,
				ToolGetCallees,
				ToolFindFunctionCallChain,
				ToolFindDeadCode,
				ToolGetIndexStatus,
				ToolFindTool,
				ToolCallTool,
			},
		},
	}

	for _, tc := range cases {
		t.Run(string(tc.surface), func(t *testing.T) {
			var logBuf bytes.Buffer
			srv := NewServer(nil,
				WithSurface(tc.surface),
				WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))),
			)

			req := mustMarshalJSON(t, JSONRPCRequest{
				JSONRPC: JSONRPCVersion,
				ID:      json.RawMessage("1"),
				Method:  "tools/list",
			})
			var out bytes.Buffer
			if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(req, '\n')), &out); err != nil {
				t.Fatalf("ServeStdio() error = %v", err)
			}

			responses := readAllResponses(t, &out)
			if len(responses) != 1 {
				t.Fatalf("got %d responses, want 1", len(responses))
			}
			toolsRaw := responses[0].Result.(map[string]any)["tools"].([]any)
			var got []string
			for _, item := range toolsRaw {
				got = append(got, item.(map[string]any)["name"].(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tools/list(%s) = %v, want %v", tc.surface, got, tc.want)
			}
		})
	}
}

func TestRouterFindToolCallToolAndDirectGetIndexStatus(t *testing.T) {
	t.Parallel()

	called := 0
	exec := &stubExecutor{
		fn: func(_ context.Context, toolName string, _ map[string]any) (apicontract.ResponseEnvelope, error) {
			called++
			return apicontract.ResponseEnvelope{
				Data: map[string]any{"store": "sqlite", "tool": toolName, "file_count": 42},
				Truth: &apicontract.TruthEnvelope{
					Level:      apicontract.TruthLevelExact,
					Capability: "localgraph." + toolName,
					Profile:    apicontract.ProfileLocalLightweight,
					Basis:      apicontract.TruthBasisRuntimeState,
					Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
				},
			}, nil
		},
	}
	indexer := &stubAutoIndexer{}
	var logBuf bytes.Buffer
	srv := NewServer(exec,
		WithAutoIndexer(indexer),
		WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))),
	)

	var in bytes.Buffer
	in.Write(mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params: mustMarshalRaw(t, ToolsCallParams{
			Name:      ToolFindTool,
			Arguments: map[string]any{"query": "status"},
		}),
	}))
	in.WriteByte('\n')

	in.Write(mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "tools/call",
		Params: mustMarshalRaw(t, ToolsCallParams{
			Name: ToolCallTool,
			Arguments: map[string]any{
				"name":      ToolGetIndexStatus,
				"arguments": map[string]any{},
			},
		}),
	}))
	in.WriteByte('\n')

	in.Write(mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("3"),
		Method:  "tools/call",
		Params: mustMarshalRaw(t, ToolsCallParams{
			Name:      ToolGetIndexStatus,
			Arguments: map[string]any{},
		}),
	}))
	in.WriteByte('\n')

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), &in, &out); err != nil {
		t.Fatalf("ServeStdio() error = %v", err)
	}

	responses := readAllResponses(t, &out)
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}

	findRes := responses[0].Result.(map[string]any)
	findData := findRes["structuredContent"].(map[string]any)["data"].(map[string]any)
	foundTools := findData["tools"].([]any)
	if len(foundTools) != 1 || foundTools[0].(map[string]any)["name"] != ToolGetIndexStatus {
		t.Fatalf("find_tool(status) = %+v, want [get_index_status]", foundTools)
	}

	if called != 2 {
		t.Errorf("executor called %d times, want 2", called)
	}
	if indexer.calls != 2 {
		t.Errorf("autoIndexer called %d times, want 2", indexer.calls)
	}

	snap := srv.MetricsSnapshot()
	if snap.CallsTotal != 3 || snap.AutoIndexRuns != 2 || snap.ErrorsTotal != 0 {
		t.Errorf("unexpected metrics snapshot: %+v", snap)
	}
}

func TestAutoIndexerErrorSurfacesStructuredError(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	indexer := &stubAutoIndexer{err: errors.New("sqlite store busy")}
	srv := NewServer(nil,
		WithAutoIndexer(indexer),
		WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))),
	)

	req := mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params: mustMarshalRaw(t, ToolsCallParams{
			Name:      ToolGetIndexStatus,
			Arguments: map[string]any{},
		}),
	})
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(req, '\n')), &out); err != nil {
		t.Fatalf("ServeStdio() error = %v", err)
	}

	responses := readAllResponses(t, &out)
	resMap := responses[0].Result.(map[string]any)
	if isErr, _ := resMap["isError"].(bool); !isErr {
		t.Fatalf("expected isError=true when AutoIndexer fails, got %+v", resMap)
	}
	snap := srv.MetricsSnapshot()
	if snap.AutoIndexErrors != 1 || snap.ErrorsTotal != 1 {
		t.Errorf("unexpected metrics after AutoIndexer failure: %+v", snap)
	}
}

func TestParseSurfaceValidation(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]Surface{
		"":            SurfaceCoreRouter,
		"core_router": SurfaceCoreRouter,
		"ROUTER":      SurfaceRouter,
		"full":        SurfaceFull,
	} {
		got, err := ParseSurface(raw)
		if err != nil || got != want {
			t.Errorf("ParseSurface(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	if _, err := ParseSurface("unknown_surface"); err == nil {
		t.Fatal("ParseSurface(unknown_surface) succeeded, want error")
	}
}

func readAllResponses(t *testing.T, buf *bytes.Buffer) []JSONRPCResponse {
	t.Helper()
	var responses []JSONRPCResponse
	scanner := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	scanner.Buffer(make([]byte, 64*1024), MaxLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var resp JSONRPCResponse
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("stdout contained non-JSON-RPC line %q: %v", string(line), err)
		}
		if resp.JSONRPC != JSONRPCVersion {
			t.Fatalf("response jsonrpc = %q, want %q", resp.JSONRPC, JSONRPCVersion)
		}
		responses = append(responses, resp)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner error = %v", err)
	}
	return responses
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	return b
}

func mustMarshalRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	return json.RawMessage(mustMarshalJSON(t, v))
}

func TestServerPreservesTypedExecutorErrors(t *testing.T) {
	t.Parallel()

	exec := &stubExecutor{
		fn: func(_ context.Context, toolName string, _ map[string]any) (apicontract.ResponseEnvelope, error) {
			return apicontract.ResponseEnvelope{
				Error: &apicontract.ErrorEnvelope{
					Code:       apicontract.ErrorCodeOverloaded,
					Capability: "localgraph." + toolName,
					Message:    "sqlite store busy",
				},
			}, errors.New("localgraph store busy")
		},
	}

	var logBuf bytes.Buffer
	srv := NewServer(exec, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))
	req := mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("1"),
		Method:  "tools/call",
		Params: mustMarshalRaw(t, ToolsCallParams{
			Name:      ToolFindSymbol,
			Arguments: map[string]any{"symbol": "Foo"},
		}),
	})
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(req, '\n')), &out); err != nil {
		t.Fatalf("ServeStdio() error = %v", err)
	}
	resps := readAllResponses(t, &out)
	resMap := resps[0].Result.(map[string]any)
	sc := resMap["structuredContent"].(map[string]any)
	errObj := sc["error"].(map[string]any)
	if errObj["code"] != string(apicontract.ErrorCodeOverloaded) {
		t.Fatalf("error code = %v, want %s (must preserve typed executor error)", errObj["code"], apicontract.ErrorCodeOverloaded)
	}
}

func TestServeStdioOversizedLineRecoversWithoutAborting(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	srv := NewServer(nil, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	var in bytes.Buffer
	// Frame 1: exceeds MaxLineBytes (4 MiB) by 2 KiB.
	in.WriteString(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"`)
	in.Write(bytes.Repeat([]byte("x"), MaxLineBytes+2048))
	in.WriteString(`"}}`)
	in.WriteByte('\n')

	// Frame 2: valid ping after the oversized frame must still succeed.
	in.Write(mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("2"),
		Method:  "ping",
	}))
	in.WriteByte('\n')

	// Frame 3: valid tools/list without trailing newline at EOF must also succeed.
	in.Write(mustMarshalJSON(t, JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage("3"),
		Method:  "tools/list",
	}))

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), &in, &out); err != nil {
		t.Fatalf("ServeStdio() aborted on oversized frame: %v", err)
	}

	responses := readAllResponses(t, &out)
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3 (error + ping + tools/list)", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != ErrCodeParse {
		t.Fatalf("frame 1 response = %+v, want JSON-RPC -32700 parse error", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Errorf("frame 1 error id = %s, want null", string(responses[0].ID))
	}
	if responses[1].Error != nil || string(responses[1].ID) != "2" {
		t.Fatalf("frame 2 ping after oversized frame failed: %+v", responses[1])
	}
	if responses[2].Error != nil || string(responses[2].ID) != "3" {
		t.Fatalf("frame 3 tools/list at EOF failed: %+v", responses[2])
	}
	if !strings.Contains(logBuf.String(), "json-rpc frame exceeds max line size") {
		t.Errorf("expected warning in stderr log buffer, got %q", logBuf.String())
	}
}
