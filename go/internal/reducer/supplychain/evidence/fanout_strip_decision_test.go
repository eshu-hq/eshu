// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestFanOutOneHopFalseAfterStrip pins the #11173 handler consequence: the
// one-hop rule needs the stamp, so the intent a flagged retry leaves behind
// (same attempt, same owed marker, stamp stripped) runs the full pass while
// the pre-strip shape stays one hop.
func TestFanOutOneHopFalseAfterStrip(t *testing.T) {
	t.Parallel()

	stamped := reducercontract.Intent{
		IntentID: "intent-strip", Domain: reducercontract.DomainSupplyChainImpact,
		AttemptCount: 1,
		Payload: map[string]any{
			PayloadKeyFanOutOrigin:            map[string]any{"scope_id": "scope:origin"},
			PayloadKeyFanOutOwed:              false,
			finding.PayloadKeyFanOutRemaining: []any{"holder-1"},
		},
	}
	if !FanOutOneHop(stamped) {
		t.Fatal("stamped first attempt without owed is not one hop, want one hop")
	}
	stripped := stamped
	stripped.Payload = map[string]any{
		PayloadKeyFanOutOwed:              false,
		finding.PayloadKeyFanOutRemaining: []any{"holder-1"},
	}
	if FanOutOneHop(stripped) {
		t.Fatal("stripped first attempt is one hop, want the full pass")
	}
}
