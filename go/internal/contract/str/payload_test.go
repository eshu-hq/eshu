// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package str

import "testing"

func TestPayloadStr(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"present": "  hello  ",
		"nil":     nil,
		"int":     42,
	}
	if got := PayloadStr(payload, "present"); got != "hello" {
		t.Fatalf("PayloadStr(present) = %q, want hello", got)
	}
	if got := PayloadStr(payload, "nil"); got != "" {
		t.Fatalf("PayloadStr(nil) = %q, want empty", got)
	}
	if got := PayloadStr(payload, "missing"); got != "" {
		t.Fatalf("PayloadStr(missing) = %q, want empty", got)
	}
	if got := PayloadStr(payload, "int"); got != "42" {
		t.Fatalf("PayloadStr(int) = %q, want 42", got)
	}
}
