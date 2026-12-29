// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestCompletionGuardFunctionBodyFromPublicOnlyBaseline is the fast
// non-live guard for NF-02: the guard function lives in
// 002_baseline_public_only.sql, so completionGuardFunctionBody must find a
// non-empty body there without any database.
func TestCompletionGuardFunctionBodyFromPublicOnlyBaseline(t *testing.T) {
	t.Parallel()

	body := completionGuardFunctionBody(t)
	if strings.TrimSpace(body) == "" {
		t.Fatal("completionGuardFunctionBody returned an empty body")
	}
	for _, want := range []string{
		"scanner_advisory_public_registrations",
		"public advisory claim lacks current protected publication",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("guard function body missing %q", want)
		}
	}
}
