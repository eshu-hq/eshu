// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ScopedPassCVEIDsExported executes supply-chain reducer logic in the fanout package.
// scopedPassCVEIDs decides whether this pass re-derives a scoped set (#9779).
// Only a one-hop pass whose stamp names a bounded CVE set qualifies: the
// sentinel, a stamp without a set, and any genuine pass (including an owed
// retry, which may be establishing rows) run full.
func ScopedPassCVEIDsExported(intent reducercontract.Intent) []string {
	if !evidence.FanOutOneHop(intent) {
		return nil
	}
	stamp := evidence.FanOutStampCVEIDs(intent)
	if len(stamp) == 0 || evidence.FanOutStampSentinelExported(stamp) {
		return nil
	}
	out := append([]string(nil), stamp...)
	sort.Strings(out)
	return out
}

// NewFanOutState starts a findings pass's fan-out state: the stamp to
// consume, when the pass carried one, and the full-pass marker the handler
// computed for this pass (write.fullPassMarker).
func NewFanOutState(intent reducercontract.Intent, write writer.SupplyChainImpactWriteResult) FanOutState {
	stamped := evidence.FanOutOriginStamped(intent)
	state := FanOutState{ConsumeOrigin: stamped, FullPassMarker: write.FullPassMarker}
	if stamped {
		state.ExpectedOrigin = FanOutOriginOf(intent)
	}
	return state
}
