// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

// TestRunReadOnlyToolHonorsResponseByteBudgetEnv pins the Ask Eshu seam to the
// same ESHU_MCP_RESPONSE_BYTE_BUDGET the MCP server reads.
func TestRunReadOnlyToolHonorsResponseByteBudgetEnv(t *testing.T) {
	handler := bigRowsHandler(t, 200, 512)
	run := func(t *testing.T) string {
		t.Helper()
		envelope, _, _, err := RunReadOnlyTool(context.Background(), handler, "find_symbol",
			map[string]any{"symbol": "Handle", "limit": 5}, "",
			slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil || envelope == nil {
			t.Fatalf("RunReadOnlyTool() = (%#v, %v), want an envelope", envelope, err)
		}
		if envelope.Error == nil {
			return ""
		}
		return string(envelope.Error.Code)
	}

	for name, tt := range map[string]struct {
		budget   string
		wantCode string
	}{
		"unset uses the default": {budget: "", wantCode: string(errorCodeResponseOverBudget)},
		"raised budget":          {budget: "1048576", wantCode: ""},
		"lowered budget":         {budget: "1024", wantCode: string(errorCodeResponseOverBudget)},
		"invalid value":          {budget: "nope", wantCode: string(errorCodeResponseOverBudget)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(responseByteBudgetEnv, tt.budget)
			if got := run(t); got != tt.wantCode {
				t.Fatalf("budget %q error code = %q, want %q", tt.budget, got, tt.wantCode)
			}
		})
	}
}
