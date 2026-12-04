// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestDeadIaCPublicBoundTextMatchesTheConstants keeps every client-facing
// statement of a dead-IaC bound in step with the enforced constant, so a
// bound change cannot leave the error body or the published contract naming
// the old number. Prose docs are not read here: a test input must stay in
// the lockstep manifest, which would cost every docs-only change.
func TestDeadIaCPublicBoundTextMatchesTheConstants(t *testing.T) {
	t.Parallel()

	body := fmt.Sprintf("%d MiB", deadIaCRequestMaxBytes>>20)
	content := fmt.Sprintf("%d MiB", deadIaCContentMaxBytes>>20)
	selectors := fmt.Sprintf("%d ", deadIaCMaxRepoIDs)
	if !strings.Contains(deadIaCContentBudgetMessage, content) {
		t.Errorf("422 message %q does not name %q", deadIaCContentBudgetMessage, content)
	}
	for path, wants := range map[string][]string{
		"../openapi/paths/iac/routes.go": {body, content, selectors + "repository selectors"},
		"../../mcp/tools_codebase.go":    {content, selectors + "selectors"},
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		// Descriptions may wrap, so compare against whitespace-collapsed text.
		text := strings.Join(strings.Fields(string(raw)), " ")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not state %q", path, want)
			}
		}
	}
}
