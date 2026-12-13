// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
)

// TestPrebuiltCollapseCountsResourceFallbackOnlyUnderDual pins
// eshu_dp_mcp_response_resource_fallback_total as a dual-only signal: a
// structured prebuilt result has no embedded resource to keep.
func TestPrebuiltCollapseCountsResourceFallbackOnlyUnderDual(t *testing.T) {
	// Not parallel: installs a process-global meter provider.
	const budget = 4 * 1024
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	body := strings.Repeat("x", 3*1024)

	for name, tt := range map[string]struct {
		mode    resultshape.Mode
		isError bool
		want    int64
	}{
		"structured answer": {mode: resultshape.Structured, want: 0},
		"structured error":  {mode: resultshape.Structured, isError: true, want: 0},
		"dual answer":       {mode: resultshape.Dual, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			reader := budgetMetricsForTest(t)
			out := budgetPrebuilt(tt.mode, "find_tool", mcpToolResult{
				Content:           []mcpContent{{Type: "text", Text: body}},
				StructuredContent: map[string]any{"body": body},
				IsError:           tt.isError,
			}, logger, budget)
			if out.StructuredContent != nil && len(out.Content) == 1 && out.Content[0].Text == body {
				t.Fatal("oversized prebuilt result kept both copies, want one")
			}
			if got := collectResourceFallbacks(t, reader, "find_tool"); got != tt.want {
				t.Fatalf("resource fallback counter = %d, want %d", got, tt.want)
			}
		})
	}
}
