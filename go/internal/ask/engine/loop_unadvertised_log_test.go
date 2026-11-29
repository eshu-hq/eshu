// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/ask/provider"
)

// TestRefusedUnadvertisedCallLogsBoundedFields pins the operator signal for a
// refused call: one WARN record with the fixed message and reason label, and a
// tool field capped at maxLoggedToolNameBytes without splitting a UTF-8 rune.
func TestRefusedUnadvertisedCallLogsBoundedFields(t *testing.T) {
	t.Parallel()

	// 127 ASCII bytes then a 3-byte rune straddles the 128-byte cap.
	hostile := strings.Repeat("a", maxLoggedToolNameBytes-1) + strings.Repeat("€", 50)
	adapter := &scriptedAdapter{
		turns: []provider.Completion{
			{ToolCalls: []provider.ToolCall{{ID: "c1", Name: hostile}}},
			{Text: "done"},
		},
		errOnIdx: -1,
	}
	eng, err := New(adapter, &recordingRunner{env: supportedEnvelope()}, advertisedFindCode(), DefaultOptions())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var buf bytes.Buffer
	eng.SetLogger(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	if _, err := eng.Ask(context.Background(), "what is x?"); err != nil {
		t.Fatalf("Ask: %v", err)
	}

	var found []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if rec["msg"] == "ask: refused unadvertised tool call before dispatch" {
			found = append(found, rec)
		}
	}
	if len(found) != 1 {
		t.Fatalf("refusal log records = %d, want 1; log:\n%s", len(found), buf.String())
	}
	rec := found[0]
	if rec["level"] != "WARN" || rec["reason"] != "not_advertised" {
		t.Errorf("refusal record level=%v reason=%v, want WARN not_advertised", rec["level"], rec["reason"])
	}
	tool, _ := rec["tool"].(string)
	if want := strings.Repeat("a", maxLoggedToolNameBytes-1); tool != want {
		t.Errorf("logged tool = %q (%d bytes), want the %d-byte prefix that ends before the straddling rune", tool, len(tool), len(want))
	}
	if !utf8.ValidString(tool) {
		t.Errorf("logged tool %q is not valid UTF-8", tool)
	}
}

// TestTruncateOnRune covers the cap helper's boundaries.
func TestTruncateOnRune(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"short", "ask", 128, "ask"},
		{"exact", "abcd", 4, "abcd"},
		{"ascii cut", "abcdef", 4, "abcd"},
		{"rune straddles", "ab€", 4, "ab"},
		{"rune ends at cap", "a€b", 4, "a€"},
		{"empty", "", 4, ""},
	}
	for _, tc := range cases {
		if got := truncateOnRune(tc.in, tc.max); got != tc.want {
			t.Errorf("%s: truncateOnRune(%q, %d) = %q, want %q", tc.name, tc.in, tc.max, got, tc.want)
		}
	}
}
