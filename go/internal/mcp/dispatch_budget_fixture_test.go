// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
)

// routeSizedResponseByteBudget is the ceiling the per-route clips, handles
// modes, and default page sizes were measured against. It is larger than
// defaultToolResponseByteBudget: tests of those route guarantees name it
// explicitly, and dispatch_budget_default_test.go pins what the same handlers
// answer at the default.
const routeSizedResponseByteBudget = 256 * 1024

// dispatchRouteSized is dispatchTool under routeSizedResponseByteBudget.
func dispatchRouteSized(
	ctx context.Context,
	handler http.Handler,
	toolName string,
	args map[string]any,
	authHeader string,
	logger *slog.Logger,
) (*dispatchResult, error) {
	return dispatchToolWithOptions(ctx, handler, toolName, args, authHeader, logger, dispatchOptions{
		timeout:            defaultToolDispatchTimeout,
		responseByteBudget: routeSizedResponseByteBudget,
	})
}

// requireRouteSizedResponse dispatches toolName through the real dispatcher
// under routeSizedResponseByteBudget and fails when the reply is the canonical
// mcp_response_over_budget error or is larger than that budget by the
// dispatcher's own estimateResponseBytes. It returns the dispatch result so a
// caller can also assert the payload's markers. Fixtures behind handler must be
// real query handlers over fake readers, never a synthetic oversized body.
func requireRouteSizedResponse(
	t *testing.T,
	toolName string,
	handler http.Handler,
	args map[string]any,
) *dispatchResult {
	t.Helper()

	result, err := dispatchRouteSized(
		context.Background(),
		handler,
		toolName,
		args,
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool(%s) error = %v, want nil", toolName, err)
	}
	if result == nil {
		t.Fatalf("dispatchTool(%s) = nil, want a result", toolName)
	}
	if result.IsError {
		code, details := "", map[string]any(nil)
		if result.Envelope != nil && result.Envelope.Error != nil {
			code, details = string(result.Envelope.Error.Code), result.Envelope.Error.Details
		}
		t.Fatalf("dispatchTool(%s) default-args reply is an error code=%q details=%v, want a success within budget",
			toolName, code, details)
	}
	size := estimateResponseBytes(result)
	if size > routeSizedResponseByteBudget {
		t.Fatalf("%s default-args response = %d bytes, want <= %d", toolName, size, routeSizedResponseByteBudget)
	}
	t.Logf("%s default-args response_bytes=%d budget=%d", toolName, size, routeSizedResponseByteBudget)
	return result
}
