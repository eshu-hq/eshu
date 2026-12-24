// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"io"
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
)

// toolRunner is a Runner that dispatches tool calls in-process directly
// through the Eshu query API handler using toolcatalog.RunReadOnlyTool. It is
// the production wiring used by the Ask Eshu engine for bearer and
// browser-session requests. The MCP transport itself lives in the eshu-mcp
// satellite; this runner needs no MCP server.
type toolRunner struct {
	handler    http.Handler
	authHeader string
	logger     *slog.Logger
}

// NewToolRunner returns a Runner backed by the given API handler.
//
// handler is the Eshu API mux. All reads are dispatched in-process: no network
// socket is opened and no external process is forked.
//
// authHeader is the explicit legacy non-HTTP runner credential. HTTP Ask calls
// carry a request-credential marker in context and never use this fallback.
// Every nested HTTP request runs through the supplied authenticated handler.
//
// If logger is nil, a discard logger is used; the caller is not required to
// provide one.
func NewToolRunner(handler http.Handler, authHeader string, logger *slog.Logger) Runner {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &toolRunner{
		handler:    handler,
		authHeader: authHeader,
		logger:     logger,
	}
}

// NewMCPRunner is the pre-#13258 name for NewToolRunner, kept so external
// wiring compiled against the old constructor keeps working while it
// migrates. New code should use NewToolRunner.
func NewMCPRunner(handler http.Handler, authHeader string, logger *slog.Logger) Runner {
	return NewToolRunner(handler, authHeader, logger)
}

// Run dispatches the named read-only tool call in-process and returns a
// RunResult describing the outcome.
//
// Error handling:
//   - A non-nil error is returned for transport or dispatch failures (unknown
//     tool name, handler panic recovery, parse failure). The caller should treat
//     these as hard failures.
//   - When the tool returns a canonical ResponseEnvelope (isError or not), the
//     envelope is preserved in RunResult.Envelope so its error truth becomes an
//     unsupported AnswerPacket downstream; see Runner interface doc.
//   - When the tool returns plain JSON (no canonical envelope), the decoded value
//     is preserved in RunResult.Value so the engine can feed it to the LLM.
func (r *toolRunner) Run(ctx context.Context, toolName string, args map[string]any) (RunResult, error) {
	credentials, marked := callerCredentialsFromContext(ctx)
	if err := validateCallerCredentials(ctx, credentials, marked); err != nil {
		return RunResult{}, err
	}
	handler := r.handler
	authHeader := r.authHeader
	if marked {
		// The adapter applies the accepted caller's immutable credentials to
		// each generated inner request before the full auth middleware runs.
		handler = callerCredentialHandler{next: handler, credentials: credentials}
		authHeader = ""
	}
	envelope, value, _, err := toolcatalog.RunReadOnlyTool(ctx, handler, toolName, args, authHeader, r.logger) // isError is intentionally discarded — the envelope is returned regardless so its error truth becomes an unsupported AnswerPacket downstream; see Run doc.
	if err != nil {
		return RunResult{}, err
	}
	return RunResult{Envelope: envelope, Value: value}, nil
}
