// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"strings"
	"testing"
)

func TestDriftConfigGenerationMismatchErrorContract(t *testing.T) {
	t.Parallel()

	err := &DriftConfigGenerationMismatchError{
		ScopeID:          "repository:stack-infra",
		AnchorGeneration: "gen-old",
		ActiveGeneration: "gen-new",
	}
	if !err.Retryable() {
		t.Fatal("Retryable() = false, want true")
	}
	if got := err.FailureClass(); got != TerraformDriftOverlayGenerationMismatchFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", got, TerraformDriftOverlayGenerationMismatchFailureClass)
	}
	if msg := err.Error(); !strings.Contains(msg, "gen-old") || !strings.Contains(msg, "gen-new") {
		t.Fatalf("Error() = %q, want anchor and active generation IDs", msg)
	}
}
