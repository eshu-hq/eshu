// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package visualization

import (
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/evidence"
	contractviz "github.com/eshu-hq/eshu/go/internal/query/querycontract/visualization"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestEvidenceCitationUnsupportedPacketCapsCallerNextCalls proves the
// zero-citations branch no longer echoes an unbounded caller-supplied
// recommended_next_calls list.
func TestEvidenceCitationUnsupportedPacketCapsCallerNextCalls(t *testing.T) {
	calls := make([]map[string]any, 0, contractviz.VisualizationMaxNextCalls+15)
	for i := 0; i < contractviz.VisualizationMaxNextCalls+15; i++ {
		calls = append(calls, map[string]any{"tool": fmt.Sprintf("tool_%03d", i)})
	}
	packet := BuildEvidenceCitationPacket(evidence.EvidenceCitationResponse{RecommendedNextCalls: calls}, testutil.FreshTruth())

	if packet.Supported {
		t.Fatalf("packet.Supported = true, want unsupported zero-citation packet")
	}
	if got, want := len(packet.RecommendedNextCalls), contractviz.VisualizationMaxNextCalls; got != want {
		t.Fatalf("len(recommended_next_calls) = %d, want %d", got, want)
	}
	if got := packet.RecommendedNextCalls[0]["tool"]; got != "tool_000" {
		t.Fatalf("first next call = %v, want caller order preserved", got)
	}
	if !slices.Contains(packet.Limitations, contractviz.VisualizationNextCallsTruncatedReason) {
		t.Fatalf("limitations = %v, want truncation reason", packet.Limitations)
	}
	if len(calls) != contractviz.VisualizationMaxNextCalls+15 {
		t.Fatalf("caller slice was mutated")
	}
}
