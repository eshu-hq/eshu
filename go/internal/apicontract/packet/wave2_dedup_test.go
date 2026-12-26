// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packet

import (
	"strings"
	"testing"
)

// TestRenderMarkdownListsScopeSubjectsInSortedOrder pins the Wave 2 migration
// of renderInvestigationPacketMarkdown from the hand-rolled sortedKeys helper
// to slices.Sorted(maps.Keys(...)): scope subject keys must render in
// ascending order regardless of map iteration order.
func TestRenderMarkdownListsScopeSubjectsInSortedOrder(t *testing.T) {
	t.Parallel()

	packet := InvestigationEvidencePacket{}
	packet.Identity.Subject = map[string]string{
		"zeta":  "z-value",
		"apple": "a-value",
		"mango": "m-value",
	}

	rendered := renderInvestigationPacketMarkdown(packet)

	apple := strings.Index(rendered, "- apple: `a-value`")
	mango := strings.Index(rendered, "- mango: `m-value`")
	zeta := strings.Index(rendered, "- zeta: `z-value`")
	if apple == -1 || mango == -1 || zeta == -1 {
		t.Fatalf("rendered markdown is missing scope lines:\n%s", rendered)
	}
	if apple >= mango || mango >= zeta {
		t.Fatalf("scope subjects out of order (apple=%d mango=%d zeta=%d):\n%s", apple, mango, zeta, rendered)
	}
}
